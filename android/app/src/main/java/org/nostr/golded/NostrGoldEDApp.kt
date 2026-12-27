package org.nostr.golded

import android.app.Application
import android.content.Context
import android.content.Intent
import android.util.Log
import org.nostr.golded.ui.CrashReportActivity
import java.io.File
import java.io.PrintWriter
import java.io.StringWriter

class NostrGoldEDApp : Application() {

    companion object {
        private const val TAG = "NostrGoldEDApp"
        lateinit var instance: NostrGoldEDApp
            private set
    }

    override fun attachBaseContext(base: Context) {
        super.attachBaseContext(org.nostr.golded.util.LocaleHelper.applyLocale(base))
    }

    override fun onCreate() {
        super.onCreate()
        instance = this

        try {
            val dbKey = org.nostr.golded.security.BiometricKeyManager.getOrGenerateDatabaseKey(this)
            if (dbKey.isNotBlank()) {
                mobile.Mobile.setDatabaseKey(dbKey)
                mobile.Mobile.getEngine()?.setDatabaseKey(dbKey)
                Log.i(TAG, "Early database encryption master key unlocked and passed to Go runtime")
            }
        } catch (t: Throwable) {
            Log.w(TAG, "Early master key initialization notice: ${t.message}")
        }

        try {
            val dataDir = filesDir.absolutePath
            mobile.Mobile.setBaseDataDir(dataDir)
            mobile.Mobile.addSearchBase(dataDir)
            Log.i(TAG, "Early Go runtime base directory set to: $dataDir")
        } catch (t: Throwable) {
            Log.w(TAG, "Early setBaseDataDir notice: ${t.message}")
        }

        val defaultHandler = Thread.getDefaultUncaughtExceptionHandler()

        Thread.setDefaultUncaughtExceptionHandler { thread, throwable ->
            val sw = StringWriter()
            val pw = PrintWriter(sw)
            throwable.printStackTrace(pw)
            val stackTrace = sw.toString()
            Log.e(TAG, "FATAL CRASH in thread ${thread.name}:\n$stackTrace")

            try {
                val crashFile = File(filesDir, "crash_log.txt")
                crashFile.writeText("Thread: ${thread.name}\nTimestamp: ${System.currentTimeMillis()}\n\n$stackTrace")

                getExternalFilesDir(null)?.let { ext ->
                    File(ext, "crash_log.txt").writeText("Thread: ${thread.name}\nTimestamp: ${System.currentTimeMillis()}\n\n$stackTrace")
                }
            } catch (_: Throwable) {}

            try {
                val intent = Intent(this, CrashReportActivity::class.java).apply {
                    putExtra("error", stackTrace)
                    putExtra("thread", thread.name)
                    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK)
                }
                startActivity(intent)
            } catch (_: Throwable) {
                defaultHandler?.uncaughtException(thread, throwable)
            }

            android.os.Process.killProcess(android.os.Process.myPid())
            System.exit(10)
        }
    }
}
