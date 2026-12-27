package org.nostr.golded.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import org.nostr.golded.theme.*

@Composable
private fun GoldOptionChip(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier
) {
    val bg = if (selected) GoldPrimary.copy(alpha = 0.18f) else Color.White.copy(alpha = 0.04f)
    val borderColor = if (selected) GoldPrimary else Color.White.copy(alpha = 0.18f)
    val textColor = if (selected) GoldPrimary else Color.White.copy(alpha = 0.85f)
    Box(
        modifier = modifier
            .clip(RoundedCornerShape(10.dp))
            .background(bg)
            .border(1.dp, borderColor, RoundedCornerShape(10.dp))
            .clickable(onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 9.dp),
        contentAlignment = Alignment.Center
    ) {
        Text(
            text = label,
            fontSize = 12.sp,
            fontWeight = if (selected) FontWeight.Bold else FontWeight.Medium,
            color = textColor,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ProfileSecuritySetupDialog(
    profileName: String,
    canUseBiometric: Boolean,
    initialPrivacyMode: String = "secret",
    isSaving: Boolean = false,
    externalError: String? = null,
    onConfirm: (
        privacyMode: String,
        csPreset: String,
        lockMode: String,
        autoLockTimeoutSec: Int,
        coverTrafficEnabled: Boolean,
        passphrase: String,
        recoveryPassword: String
    ) -> Unit
) {
    var privacyMode by remember(profileName) { mutableStateOf(initialPrivacyMode) }
    var csPreset by remember { mutableStateOf("balanced") }
    var lockMode by remember { mutableStateOf(if (canUseBiometric) "keystore_biometric" else "none") }
    var autoLockSec by remember { mutableStateOf(if (lockMode == "none") -1 else 300) }
    var coverTraffic by remember { mutableStateOf(true) }
    var passphrase by remember { mutableStateOf("") }
    var recoveryPassword by remember { mutableStateOf("") }
    var errorMsg by remember { mutableStateOf<String?>(null) }
    val keyboard = LocalSoftwareKeyboardController.current

    Dialog(
        onDismissRequest = {},
        properties = DialogProperties(dismissOnBackPress = false, dismissOnClickOutside = false)
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(16.dp))
                .background(SurfaceDark)
                .border(1.dp, GoldPrimary.copy(alpha = 0.4f), RoundedCornerShape(16.dp))
                .padding(18.dp)
                .verticalScroll(rememberScrollState()),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(
                text = "🛡️ Profile Security: $profileName",
                fontSize = 16.sp,
                fontFamily = FontFamily.Monospace,
                fontWeight = FontWeight.Bold,
                color = GoldPrimary
            )
            Text(
                text = "Configure protection before connecting to relays.",
                fontSize = 12.sp,
                color = TextSecondary
            )

            Text("Operating Mode", fontSize = 12.sp, fontWeight = FontWeight.Bold, color = Color.White)
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                GoldOptionChip(
                    label = "🧅 Secret (Tor)",
                    selected = privacyMode == "secret",
                    onClick = { privacyMode = "secret" },
                    modifier = Modifier.weight(1f)
                )
                GoldOptionChip(
                    label = "🌐 Normal",
                    selected = privacyMode == "normal",
                    onClick = { privacyMode = "normal" },
                    modifier = Modifier.weight(1f)
                )
            }

            Text("Content Security", fontSize = 12.sp, fontWeight = FontWeight.Bold, color = Color.White)
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                listOf("paranoid" to "Paranoid", "balanced" to "Balanced", "permissive" to "Permissive").forEach { (id, lbl) ->
                    GoldOptionChip(
                        label = lbl,
                        selected = csPreset == id,
                        onClick = { csPreset = id },
                        modifier = Modifier.weight(1f)
                    )
                }
            }

            Text("Profile Lock", fontSize = 12.sp, fontWeight = FontWeight.Bold, color = Color.White)
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (canUseBiometric) {
                    GoldOptionChip(
                        label = "🔐 Biometric / Device PIN",
                        selected = lockMode == "keystore_biometric",
                        onClick = {
                            lockMode = "keystore_biometric"
                            if (autoLockSec < 0) autoLockSec = 300
                        },
                        modifier = Modifier.fillMaxWidth()
                    )
                }
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    GoldOptionChip(
                        label = "🔑 Passphrase",
                        selected = lockMode == "passphrase",
                        onClick = {
                            lockMode = "passphrase"
                            if (autoLockSec < 0) autoLockSec = 300
                        },
                        modifier = Modifier.weight(1f)
                    )
                    GoldOptionChip(
                        label = "🔓 None",
                        selected = lockMode == "none",
                        onClick = {
                            lockMode = "none"
                            autoLockSec = -1
                        },
                        modifier = Modifier.weight(1f)
                    )
                }
            }

            if (lockMode == "passphrase") {
                OutlinedTextField(
                    value = passphrase,
                    onValueChange = { passphrase = it; errorMsg = null },
                    label = { Text("Profile Passphrase (required)", fontSize = 12.sp) },
                    visualTransformation = PasswordVisualTransformation(),
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, imeAction = ImeAction.Next),
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
            }
            if (lockMode != "none") {
                OutlinedTextField(
                    value = recoveryPassword,
                    onValueChange = { recoveryPassword = it },
                    label = { Text("Recovery Password (optional fallback)", fontSize = 12.sp) },
                    visualTransformation = PasswordVisualTransformation(),
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, imeAction = ImeAction.Done),
                    keyboardActions = KeyboardActions(onDone = { keyboard?.hide() }),
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                Text("Auto-Lock Timeout", fontSize = 12.sp, fontWeight = FontWeight.Bold, color = Color.White)
                FlowRow(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    listOf(-1 to "Never", 0 to "Immediate", 60 to "1m", 300 to "5m", 900 to "15m").forEach { (sec, lbl) ->
                        GoldOptionChip(
                            label = lbl,
                            selected = autoLockSec == sec,
                            onClick = { autoLockSec = sec }
                        )
                    }
                }
            }

            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier
                    .fillMaxWidth()
                    .clickable { coverTraffic = !coverTraffic }
            ) {
                Checkbox(
                    checked = coverTraffic,
                    onCheckedChange = { coverTraffic = it },
                    colors = CheckboxDefaults.colors(checkedColor = GoldPrimary, checkmarkColor = Color.Black)
                )
                Text("Enable Cover Traffic (decoy NIP-59)", fontSize = 12.sp, color = Color.White)
            }

            val displayError = errorMsg ?: externalError
            if (!displayError.isNullOrBlank()) {
                Text(displayError, fontSize = 12.sp, color = AccentCrimson)
            }

            Button(
                enabled = !isSaving,
                onClick = {
                    keyboard?.hide()
                    if (lockMode == "passphrase" && passphrase.isBlank()) {
                        errorMsg = "Please enter a profile passphrase."
                        return@Button
                    }
                    errorMsg = null
                    onConfirm(privacyMode, csPreset, lockMode, autoLockSec, coverTraffic, passphrase, recoveryPassword)
                },
                colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = Color.Black),
                shape = RoundedCornerShape(12.dp),
                modifier = Modifier
                    .fillMaxWidth()
                    .height(46.dp)
            ) {
                if (isSaving) {
                    CircularProgressIndicator(
                        modifier = Modifier.size(18.dp),
                        color = Color.Black,
                        strokeWidth = 2.dp
                    )
                    Spacer(Modifier.width(8.dp))
                    Text("Saving...", fontWeight = FontWeight.Bold)
                } else {
                    Text("Save & Enter Messenger", fontWeight = FontWeight.Bold)
                }
            }
        }
    }
}

@Composable
fun ProfileUnlockDialog(
    profileName: String,
    lockMode: String,
    hasRecovery: Boolean,
    keyInvalidated: Boolean,
    errorMessage: String?,
    onUnlockBiometric: () -> Unit,
    onUnlockPassphrase: (String) -> Unit,
    onUnlockRecovery: (String, Boolean) -> Unit,
    onCancel: () -> Unit
) {
    var useRecovery by remember(keyInvalidated) { mutableStateOf(keyInvalidated) }
    var secretInput by remember { mutableStateOf("") }
    var rebindBiometric by remember(keyInvalidated) { mutableStateOf(keyInvalidated) }
    val keyboard = LocalSoftwareKeyboardController.current

    val submitSecret = {
        keyboard?.hide()
        if (secretInput.isNotBlank()) {
            if (useRecovery || keyInvalidated) {
                onUnlockRecovery(secretInput, rebindBiometric)
            } else {
                onUnlockPassphrase(secretInput)
            }
        }
    }

    Dialog(
        onDismissRequest = onCancel,
        properties = DialogProperties(dismissOnBackPress = true, dismissOnClickOutside = false)
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(16.dp))
                .background(SurfaceDark)
                .border(1.dp, GoldPrimary.copy(alpha = 0.4f), RoundedCornerShape(16.dp))
                .padding(18.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(
                text = "🔐 Unlock: $profileName",
                fontSize = 16.sp,
                fontFamily = FontFamily.Monospace,
                fontWeight = FontWeight.Bold,
                color = GoldPrimary
            )

            if (keyInvalidated) {
                Text(
                    text = "Biometric key was invalidated (e.g., fingerprint/PIN changed). Unlock with your Recovery Password.",
                    fontSize = 12.sp,
                    color = AccentCrimson
                )
            }

            if (lockMode == "keystore_biometric" && !keyInvalidated && !useRecovery) {
                Button(
                    onClick = onUnlockBiometric,
                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = Color.Black),
                    shape = RoundedCornerShape(12.dp),
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(46.dp)
                ) {
                    Text("🔓 Biometrics / Device PIN", fontWeight = FontWeight.Bold, fontSize = 13.sp, maxLines = 1)
                }
            }

            if (lockMode == "passphrase" || useRecovery || keyInvalidated) {
                OutlinedTextField(
                    value = secretInput,
                    onValueChange = { secretInput = it },
                    label = { Text(if (useRecovery || keyInvalidated) "Recovery Password" else "Profile Passphrase", fontSize = 12.sp) },
                    visualTransformation = PasswordVisualTransformation(),
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, imeAction = ImeAction.Done),
                    keyboardActions = KeyboardActions(onDone = { submitSecret() }),
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
            }

            if (hasRecovery && !keyInvalidated) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    modifier = Modifier.clickable { useRecovery = !useRecovery }
                ) {
                    Checkbox(
                        checked = useRecovery,
                        onCheckedChange = { useRecovery = it },
                        colors = CheckboxDefaults.colors(checkedColor = GoldPrimary, checkmarkColor = Color.Black)
                    )
                    Text("Use Recovery Password", fontSize = 12.sp, color = TextSecondary)
                }
            }

            if ((useRecovery || keyInvalidated) && lockMode == "keystore_biometric") {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    modifier = Modifier.clickable { rebindBiometric = !rebindBiometric }
                ) {
                    Checkbox(
                        checked = rebindBiometric,
                        onCheckedChange = { rebindBiometric = it },
                        colors = CheckboxDefaults.colors(checkedColor = GoldPrimary, checkmarkColor = Color.Black)
                    )
                    Text("Re-bind Biometrics / PIN after unlock", fontSize = 12.sp, color = Color.White)
                }
            }

            if (!errorMessage.isNullOrBlank()) {
                Text(errorMessage, fontSize = 12.sp, color = AccentCrimson)
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                OutlinedButton(onClick = onCancel, modifier = Modifier.weight(1f)) {
                    Text("Cancel")
                }
                if (lockMode == "passphrase" || useRecovery || keyInvalidated) {
                    Button(
                        onClick = submitSecret,
                        enabled = secretInput.isNotBlank(),
                        colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = Color.Black),
                        modifier = Modifier.weight(1f)
                    ) {
                        Text("Unlock", fontWeight = FontWeight.Bold)
                    }
                }
            }
        }
    }
}
