# Proguard rules for Nostr GoldED

# Keep Go mobile JNI bridge
-keep class go.** { *; }
-keep class mobile.** { *; }

# Keep app components
-keep class org.nostr.golded.** { *; }
-keepclassmembers class org.nostr.golded.** { *; }

# Keep ZXing QR scanner
-keep class com.journeyapps.barcodescanner.** { *; }
-keep class com.google.zxing.** { *; }

# Don't warn for optional external refs
-dontwarn java.awt.**
-keepattributes *Annotation*,Signature,InnerClasses,EnclosingMethod

# Strip verbose/debug/info logs in release bytecode
-assumenosideeffects class android.util.Log {
    public static boolean isLoggable(java.lang.String, int);
    public static int v(...);
    public static int d(...);
    public static int i(...);
}
