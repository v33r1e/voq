package org.nostr.golded.media

import android.annotation.SuppressLint
import android.content.Context
import android.graphics.ImageFormat
import android.hardware.camera2.CameraCaptureSession
import android.hardware.camera2.CameraCharacteristics
import android.hardware.camera2.CameraDevice
import android.hardware.camera2.CameraManager
import android.hardware.camera2.CaptureRequest
import android.media.ImageReader
import android.os.Handler
import android.os.HandlerThread
import android.util.Log

/**
 * Minimal Camera2 capture pipeline for ASCII video: front camera, 640x480
 * YUV_420_888 frames throttled to ~8 fps; only the Y plane (luminance) is
 * forwarded. No CameraX dependency (keeps the binary small).
 */
object AsciiVideoCamera {
    private const val TAG = "AsciiVideoCamera"
    private const val FRAME_INTERVAL_MS = 120L

    private var thread: HandlerThread? = null
    private var handler: Handler? = null
    private var device: CameraDevice? = null
    private var captureSession: CameraCaptureSession? = null
    private var reader: ImageReader? = null
    private var lastPushMs = 0L

    @Volatile
    var running = false
        private set

    @SuppressLint("MissingPermission") // CAMERA permission is checked before start()
    @Synchronized
    fun start(appContext: Context, onFrame: (ByteArray, Long, Long, Long) -> Unit) {
        if (running) return
        val cm = appContext.getSystemService(Context.CAMERA_SERVICE) as? CameraManager ?: return
        val cameraId = cm.cameraIdList.firstOrNull { id ->
            try {
                cm.getCameraCharacteristics(id).get(CameraCharacteristics.LENS_FACING) ==
                        CameraCharacteristics.LENS_FACING_FRONT
            } catch (_: Exception) {
                false
            }
        } ?: cm.cameraIdList.firstOrNull() ?: run {
            Log.w(TAG, "No camera available")
            return
        }

        val sensorOrientation = try {
            cm.getCameraCharacteristics(cameraId).get(CameraCharacteristics.SENSOR_ORIENTATION) ?: 0
        } catch (_: Exception) {
            0
        }
        val isFront = try {
            cm.getCameraCharacteristics(cameraId).get(CameraCharacteristics.LENS_FACING) ==
                    CameraCharacteristics.LENS_FACING_FRONT
        } catch (_: Exception) {
            false
        }

        val t = HandlerThread("ascii-cam").apply { start() }
        thread = t
        handler = Handler(t.looper)

        val r = ImageReader.newInstance(640, 480, ImageFormat.YUV_420_888, 2)
        reader = r
        r.setOnImageAvailableListener({ rd ->
            val now = System.currentTimeMillis()
            if (now - lastPushMs < FRAME_INTERVAL_MS) {
                try { rd.acquireLatestImage()?.close() } catch (_: Exception) {}
                return@setOnImageAvailableListener
            }
            lastPushMs = now
            try {
                val img = rd.acquireLatestImage() ?: return@setOnImageAvailableListener
                try {
                    val plane = img.planes[0]
                    val buf = plane.buffer
                    val size = buf.remaining()
                    val raw = ByteArray(size)
                    buf.get(raw)
                    val (yOut, outW, outH) = transformYPlane(
                        raw, img.width, img.height, plane.rowStride, sensorOrientation, isFront
                    )
                    onFrame(yOut, outW.toLong(), outH.toLong(), outW.toLong())
                } finally {
                    img.close()
                }
            } catch (e: Exception) {
                Log.w(TAG, "frame error: ${e.message}")
            }
        }, handler)

        try {
            cm.openCamera(cameraId, object : CameraDevice.StateCallback() {
                override fun onOpened(cam: CameraDevice) {
                    device = cam
                    try {
                        cam.createCaptureSession(
                            listOf(r.surface),
                            object : CameraCaptureSession.StateCallback() {
                                override fun onConfigured(sess: CameraCaptureSession) {
                                    captureSession = sess
                                    try {
                                        val req = cam.createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW)
                                        req.addTarget(r.surface)
                                        req.set(CaptureRequest.CONTROL_MODE, CaptureRequest.CONTROL_MODE_AUTO)
                                        sess.setRepeatingRequest(req.build(), null, handler)
                                        running = true
                                        Log.i(TAG, "ASCII video camera started (id=$cameraId)")
                                    } catch (e: Exception) {
                                        Log.w(TAG, "setRepeatingRequest failed: ${e.message}")
                                        stop()
                                    }
                                }

                                override fun onConfigureFailed(sess: CameraCaptureSession) {
                                    Log.w(TAG, "capture session configure failed")
                                    stop()
                                }
                            },
                            handler
                        )
                    } catch (e: Exception) {
                        Log.w(TAG, "createCaptureSession failed: ${e.message}")
                        stop()
                    }
                }

                override fun onDisconnected(cam: CameraDevice) {
                    stop()
                }

                override fun onError(cam: CameraDevice, error: Int) {
                    Log.w(TAG, "camera error: $error")
                    stop()
                }
            }, handler)
        } catch (e: Exception) {
            Log.w(TAG, "openCamera failed: ${e.message}")
            stop()
        }
    }

    @Synchronized
    fun stop() {
        running = false
        try { captureSession?.close() } catch (_: Exception) {}
        captureSession = null
        try { device?.close() } catch (_: Exception) {}
        device = null
        try { reader?.close() } catch (_: Exception) {}
        reader = null
        thread?.quitSafely()
        thread = null
        handler = null
    }

    private fun transformYPlane(
        src: ByteArray,
        w: Int,
        h: Int,
        rowStride: Int,
        orientationDeg: Int,
        mirrorX: Boolean
    ): Triple<ByteArray, Int, Int> {
        val rot = ((orientationDeg % 360) + 360) % 360
        val outW = if (rot == 90 || rot == 270) h else w
        val outH = if (rot == 90 || rot == 270) w else h
        val out = ByteArray(outW * outH)
        for (dy in 0 until outH) {
            for (dx in 0 until outW) {
                val mx = if (mirrorX) (outW - 1 - dx) else dx
                val sx: Int
                val sy: Int
                when (rot) {
                    90 -> {
                        sx = dy
                        sy = h - 1 - mx
                    }
                    180 -> {
                        sx = w - 1 - mx
                        sy = h - 1 - dy
                    }
                    270 -> {
                        sx = w - 1 - dy
                        sy = mx
                    }
                    else -> {
                        sx = mx
                        sy = dy
                    }
                }
                val srcIdx = sy * rowStride + sx
                out[dy * outW + dx] = if (srcIdx in src.indices) src[srcIdx] else 0
            }
        }
        return Triple(out, outW, outH)
    }
}
