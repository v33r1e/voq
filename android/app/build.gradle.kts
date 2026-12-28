plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "org.nostr.golded"
    compileSdk = 35

    defaultConfig {
        applicationId = "org.nostr.golded"
        minSdk = 26
        targetSdk = 34
        versionCode = 88
        versionName = "1.0.88"

        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        vectorDrawables {
            useSupportLibrary = true
        }

        ndk {
            abiFilters += listOf("arm64-v8a", "armeabi-v7a")
        }
    }

    flavorDimensions += "network"
    productFlavors {
        create("prod") {
            dimension = "network"
            applicationId = "org.nostr.golded"
            buildConfigField("String", "BUILD_CHANNEL", "\"prod\"")
            manifestPlaceholders["appName"] = "VOQ"
        }
        create("devtest") {
            dimension = "network"
            applicationId = "org.nostr.golded"
            applicationIdSuffix = ".test"
            versionNameSuffix = "-test"
            buildConfigField("String", "BUILD_CHANNEL", "\"test\"")
            manifestPlaceholders["appName"] = "VOQ TEST"
        }
    }

    signingConfigs {
        getByName("debug") {
            enableV1Signing = true
            enableV2Signing = true
            enableV3Signing = true
            enableV4Signing = false
        }
        create("release") {
            val keystoreFile = project.findProperty("KEYSTORE_FILE") as String?
                ?: System.getenv("ANDROID_KEYSTORE_FILE")
            if (keystoreFile != null && file(keystoreFile).exists()) {
                storeFile = file(keystoreFile)
                storePassword = (project.findProperty("KEYSTORE_PASSWORD") as String?)
                    ?: System.getenv("ANDROID_KEYSTORE_PASSWORD") ?: ""
                keyAlias = (project.findProperty("KEY_ALIAS") as String?)
                    ?: System.getenv("ANDROID_KEY_ALIAS") ?: ""
                keyPassword = (project.findProperty("KEY_PASSWORD") as String?)
                    ?: System.getenv("ANDROID_KEY_PASSWORD") ?: storePassword
            } else {
                // Sovereign fallback for reproducible self-signed release builds
                val defaultKeystore = file("${System.getProperty("user.home")}/.android/debug.keystore")
                if (defaultKeystore.exists()) {
                    storeFile = defaultKeystore
                    storePassword = "android"
                    keyAlias = "androiddebugkey"
                    keyPassword = "android"
                }
            }
            enableV1Signing = true
            enableV2Signing = true
            enableV3Signing = true
            enableV4Signing = false
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            signingConfig = signingConfigs.getByName("release")
            ndk {
                debugSymbolLevel = "NONE"
            }
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro"
            )
        }
        debug {
            isDebuggable = true
            signingConfig = signingConfigs.getByName("debug")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }
    composeOptions {
        kotlinCompilerExtensionVersion = "1.5.11"
    }

    packaging {
        jniLibs {
            useLegacyPackaging = true
        }
        resources {
            excludes += "/META-INF/{AL2.0,LGPL2.1}"
        }
    }

    lint {
        checkReleaseBuilds = false
        abortOnError = false
    }
}

dependencies {
    // AndroidX Core & Lifecycle
    implementation("androidx.core:core-ktx:1.12.0")
    implementation("androidx.fragment:fragment-ktx:1.6.2")
    implementation("androidx.lifecycle:lifecycle-runtime-ktx:2.7.0")
    implementation("androidx.lifecycle:lifecycle-process:2.7.0")
    implementation("androidx.biometric:biometric:1.1.0")
    implementation("androidx.activity:activity-compose:1.8.2")

    // Jetpack Compose & Material 3
    implementation(platform("androidx.compose:compose-bom:2024.06.00"))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.ui:ui-graphics")
    implementation("androidx.compose.ui:ui-tooling-preview")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.material:material-icons-extended")

    // Coroutines
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.8.0")

    // Go Mobile AAR Bridge (bundled in app/libs/mobile.aar)
    implementation(files("libs/mobile.aar"))

    // QR Code generation and scanning (ZXing)
    implementation("com.google.zxing:core:3.5.3")
    implementation("com.journeyapps:zxing-android-embedded:4.3.0")

    // Hardware-accelerated video compression (Media3 Transformer)
    implementation("androidx.media3:media3-transformer:1.4.1")
    implementation("androidx.media3:media3-effect:1.4.1")
    implementation("androidx.media3:media3-common:1.4.1")
    
    // Testing
    testImplementation("junit:junit:4.13.2")
    androidTestImplementation("androidx.test.ext:junit:1.1.5")
    androidTestImplementation("androidx.test.espresso:espresso-core:3.5.1")
    androidTestImplementation(platform("androidx.compose:compose-bom:2024.06.00"))
    androidTestImplementation("androidx.compose.ui:ui-test-junit4")
    debugImplementation("androidx.compose.ui:ui-tooling")
    debugImplementation("androidx.compose.ui:ui-test-manifest")
}

// Ensure the built APK is always copied to the project root directory
afterEvaluate {
    listOf("assembleRelease", "packageRelease").forEach { taskName ->
        tasks.findByName(taskName)?.doLast {
            val releaseApk = layout.buildDirectory.file("outputs/apk/release/app-release.apk").get().asFile
            if (releaseApk.exists()) {
                val rootApk = File(rootDir.parentFile, "nostr_golded.apk")
                releaseApk.copyTo(rootApk, overwrite = true)
                println("✅ [Gradle] Copied Release APK to root: ${rootApk.absolutePath} (${rootApk.length()} bytes)")
            }
        }
    }

    listOf("assembleDebug", "packageDebug").forEach { taskName ->
        tasks.findByName(taskName)?.doLast {
            val debugApk = layout.buildDirectory.file("outputs/apk/debug/app-debug.apk").get().asFile
            if (debugApk.exists()) {
                val rootApk = File(rootDir.parentFile, "nostr_golded_debug.apk")
                debugApk.copyTo(rootApk, overwrite = true)
                println("✅ [Gradle] Copied Debug APK to root: ${rootApk.absolutePath} (${rootApk.length()} bytes)")
            }
        }
    }
}
