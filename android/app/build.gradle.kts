plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "org.nostr.golded"
    compileSdk = 35

    defaultConfig {
        applicationId = "io.github.v33r1e.voq"
        minSdk = 26
        targetSdk = 34
        versionCode = 90
        versionName = "1.0.90"

        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        vectorDrawables {
            useSupportLibrary = true
        }

        ndk {
            abiFilters += listOf("arm64-v8a", "armeabi-v7a")
        }
    }

    flavorDimensions += listOf("network", "distribution")
    productFlavors {
        create("prod") {
            dimension = "network"
            applicationId = "io.github.v33r1e.voq"
            buildConfigField("String", "BUILD_CHANNEL", "\"prod\"")
            manifestPlaceholders["appName"] = "VOQ"
        }
        create("devtest") {
            dimension = "network"
            applicationId = "io.github.v33r1e.voq"
            applicationIdSuffix = ".test"
            versionNameSuffix = "-test"
            buildConfigField("String", "BUILD_CHANNEL", "\"test\"")
            manifestPlaceholders["appName"] = "VOQ TEST"
        }
        create("standard") {
            dimension = "distribution"
            buildConfigField("boolean", "SELF_UPDATER_ENABLED", "true")
        }
        create("fdroid") {
            dimension = "distribution"
            buildConfigField("boolean", "SELF_UPDATER_ENABLED", "false")
        }
    }

    val unsignedRelease = ((project.findProperty("UNSIGNED_RELEASE") as String?)
        ?: System.getenv("ANDROID_UNSIGNED_RELEASE")
        ?: "false").trim().let { it.equals("true", ignoreCase = true) || it == "1" }

    val keystorePath = ((project.findProperty("KEYSTORE_FILE") as String?)
        ?: System.getenv("ANDROID_KEYSTORE_FILE"))?.trim()?.takeIf { it.isNotEmpty() }
    val keystoreFileObj = keystorePath?.let { file(it) }
    val keystorePasswordVal = ((project.findProperty("KEYSTORE_PASSWORD") as String?)
        ?: System.getenv("ANDROID_KEYSTORE_PASSWORD"))?.takeIf { it.isNotEmpty() }
    val keyAliasVal = ((project.findProperty("KEY_ALIAS") as String?)
        ?: System.getenv("ANDROID_KEY_ALIAS"))?.takeIf { it.isNotEmpty() }
    val keyPasswordVal = ((project.findProperty("KEY_PASSWORD") as String?)
        ?: System.getenv("ANDROID_KEY_PASSWORD"))?.takeIf { it.isNotEmpty() }
        ?: keystorePasswordVal

    val hasValidReleaseKeystore = !unsignedRelease &&
        keystoreFileObj != null &&
        keystoreFileObj.isFile &&
        keystorePasswordVal != null &&
        keyAliasVal != null &&
        keyPasswordVal != null

    signingConfigs {
        getByName("debug") {
            enableV1Signing = true
            enableV2Signing = true
            enableV3Signing = true
            enableV4Signing = false
        }
        create("release") {
            if (hasValidReleaseKeystore) {
                storeFile = keystoreFileObj
                storePassword = keystorePasswordVal
                keyAlias = keyAliasVal
                keyPassword = keyPasswordVal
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
            signingConfig = if (unsignedRelease) null else signingConfigs.getByName("release")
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

    gradle.taskGraph.whenReady {
        val releasePackagingRequested = allTasks.any { task ->
            task.project == project &&
                Regex("^(assemble|package|bundle|validateSigning).*Release$").matches(task.name)
        }
        if (releasePackagingRequested && !unsignedRelease && !hasValidReleaseKeystore) {
            val reason = when {
                keystorePath == null -> "ANDROID_KEYSTORE_FILE / -PKEYSTORE_FILE is not set."
                keystoreFileObj == null || !keystoreFileObj.isFile -> "Keystore file does not exist: $keystorePath"
                keystorePasswordVal == null -> "ANDROID_KEYSTORE_PASSWORD / -PKEYSTORE_PASSWORD is not set."
                keyAliasVal == null -> "ANDROID_KEY_ALIAS / -PKEY_ALIAS is not set."
                else -> "Release signing credentials are incomplete."
            }
            throw GradleException(
                "Refusing to build a production Release APK without a valid release keystore " +
                    "(fail-closed; debug.keystore fallback is disabled). $reason " +
                    "Set ANDROID_KEYSTORE_FILE, ANDROID_KEYSTORE_PASSWORD, ANDROID_KEY_ALIAS, " +
                    "and ANDROID_KEY_PASSWORD (or pass -PUNSIGNED_RELEASE=true for external F-Droid unsigned builds)."
            )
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

