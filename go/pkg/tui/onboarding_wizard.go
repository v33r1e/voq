package tui

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"nostr_bbs/pkg/core"
	"nostr_bbs/pkg/models"
)

// ReadLineInteractive reads a line with full in-line editing (Backspace, Delete, Left/Right, Home/End, UTF-8).
func ReadLineInteractive(prompt, defaultVal string) (string, error) {
	fmt.Print(prompt)
	termState, err := MakeRaw()
	if err != nil {
		reader := bufio.NewReader(os.Stdin)
		line, err := reader.ReadString('\n')
		return strings.TrimSpace(line), err
	}
	defer termState.Restore()

	reader := bufio.NewReader(os.Stdin)
	runes := []rune(defaultVal)
	cursorPos := len(runes)

	redraw := func() {
		fmt.Printf("\r%s%s\033[K", prompt, string(runes))
		totalLen := len([]rune(prompt)) + len(runes)
		targetCol := len([]rune(prompt)) + cursorPos
		if totalLen > targetCol {
			fmt.Printf("\033[%dD", totalLen-targetCol)
		}
	}

	redraw()

	for {
		ev, err := ReadKeyEvent(reader)
		if err != nil {
			return "", err
		}

		switch ev.Type {
		case KeyEnter:
			fmt.Print("\r\n")
			return string(runes), nil

		case KeyEsc:
			fmt.Print("\r\n")
			return "", nil

		case KeyBackspace:
			if cursorPos > 0 {
				runes = append(runes[:cursorPos-1], runes[cursorPos:]...)
				cursorPos--
				redraw()
			}

		case KeyDelete:
			if cursorPos < len(runes) {
				runes = append(runes[:cursorPos], runes[cursorPos+1:]...)
				redraw()
			}

		case KeyLeft:
			if cursorPos > 0 {
				cursorPos--
				redraw()
			}

		case KeyRight:
			if cursorPos < len(runes) {
				cursorPos++
				redraw()
			}

		case KeyHome:
			cursorPos = 0
			redraw()

		case KeyEnd:
			cursorPos = len(runes)
			redraw()

		case KeyRune:
			if ev.Rune == 3 { // Ctrl+C
				fmt.Print("\r\n")
				return "", errors.New("interrupted")
			}
			if ev.Rune == 21 { // Ctrl+U: clear line
				runes = []rune{}
				cursorPos = 0
				redraw()
				continue
			}
			if ev.Rune == 23 { // Ctrl+W: delete word
				if cursorPos > 0 {
					i := cursorPos - 1
					for i > 0 && runes[i] == ' ' {
						i--
					}
					for i > 0 && runes[i-1] != ' ' {
						i--
					}
					runes = append(runes[:i], runes[cursorPos:]...)
					cursorPos = i
					redraw()
				}
				continue
			}
			if ev.Rune >= 32 {
				runes = append(runes[:cursorPos], append([]rune{ev.Rune}, runes[cursorPos:]...)...)
				cursorPos++
				redraw()
			}
		}
	}
}

// RunNewUserWizard runs the interactive onboarding TUI wizard to create a new user profile,
// returning its profile name and network key.
func RunNewUserWizard(defaultProfile string, useTor bool) (string, string, error) {
	return RunNewUserWizardWithNetwork(defaultProfile, "", "", useTor)
}

// RunNewUserWizardWithNetwork runs the onboarding TUI wizard with a predefined network.
func RunNewUserWizardWithNetwork(defaultProfile, defaultNetKey, defaultNetName string, useTor bool) (string, string, error) {
	fmt.Println()
	fmt.Println("\033[1;36m╔══════════════════════════════════════════════════════════════════════╗\033[0m")
	fmt.Println("\033[1;36m║          ✨ NEW NOSTR BBS USER REGISTRATION WIZARD         ║\033[0m")
	fmt.Println("\033[1;36m╚══════════════════════════════════════════════════════════════════════╝\033[0m")
	fmt.Println()

	fmt.Print("\033[1;33m🔍 Connecting to Nostr BBS and scanning existing users...\033[0m ")
	scanStart := time.Now()
	existingUsers := core.ScanExistingBBSUsers(useTor, 2000*time.Millisecond)
	fmt.Printf("\033[1;32mDone (%v)!\033[0m\n", time.Since(scanStart).Round(time.Millisecond))
	fmt.Printf("   Found registered users on network: \033[1;37m%d\033[0m\n\n", len(existingUsers))

	var chosenNick string

	for {
		prompt := "\033[1;37m👤 Enter desired nickname: \033[0m"
		initialVal := ""
		if defaultProfile != "" && defaultProfile != "default" {
			initialVal = defaultProfile
		}

		input, err := ReadLineInteractive(prompt, initialVal)
		if err != nil {
			return "", "", err
		}
		input = strings.TrimSpace(input)
		if input == "" {
			fmt.Println("\033[1;31m   ❌ Nickname cannot be empty. Please enter a name.\033[0m")
			continue
		}

		if isCollision, existing := core.CheckNicknameCollision(input, existingUsers); isCollision {
			fmt.Println()
			fmt.Printf("\033[1;33m   ⚠️ WARNING: Nickname '%s' was already seen on Nostr BBS!\033[0m\n", input)
			if existing != nil {
				fmt.Printf("      Owner: \033[1;33m%s\033[0m (%s)\n", existing.Nick, existing.Npub)
				fmt.Printf("      Source: %s\n", existing.Source)
			}
			confirm, _ := ReadLineInteractive("   Register profile again with this name? (y/N): ", "n")
			if strings.EqualFold(strings.TrimSpace(confirm), "y") || strings.EqualFold(strings.TrimSpace(confirm), "yes") {
				chosenNick = input
				break
			}
			fmt.Println("      \033[1;36mPlease choose another nickname.\033[0m")
			fmt.Println()
			defaultProfile = ""
			continue
		}

		chosenNick = input
		break
	}

	netKey := defaultNetKey
	netName := defaultNetName
	if netKey == "" {
		netKey = models.BBS_NETWORK_TAG
		netName = "Nostr BBS Global"
	}

	fmt.Println()
	fmt.Printf("\033[1;32m✓ Nickname '%s' is available!\033[0m\n", chosenNick)
	fmt.Print("\033[1;33m🔑 Generating secp256k1 cryptographic keys and creating profile...\033[0m ")

	profileName, savedNetKey, npub, err := core.CreateProfileWithKeys(chosenNick, netKey, netName, existingUsers, useTor)
	if err != nil {
		return "", "", err
	}

	fmt.Printf("\033[1;32mDone!\033[0m\n\n")

	fmt.Println("\033[1;32m╔══════════════════════════════════════════════════════════════════════╗\033[0m")
	fmt.Println("\033[1;32m║               🎉 NEW PROFILE REGISTERED SUCCESSFULLY!               ║\033[0m")
	fmt.Println("\033[1;32m╚══════════════════════════════════════════════════════════════════════╝\033[0m")
	fmt.Printf("   👤 Nickname:      \033[1;37m<%s>\033[0m\n", chosenNick)
	fmt.Printf("   🌐 Network / Key: \033[1;35m%s\033[0m\n", savedNetKey)
	fmt.Printf("   🔑 Public Key:    \033[1;33m%s\033[0m\n", npub)
	fmt.Printf("   📁 Profile Name:  \033[1;36m%s\033[0m\n\n", profileName)

	return profileName, savedNetKey, nil
}

// RunStartupFlow manages the 2-step startup onboarding flow:
// Step 1: Select Network (Default Nostr BBS or custom/saved secret networks)
// Step 2: Select/Create Profile within the selected network
func RunStartupFlow(useTor bool, defaultNetKey string) (selectedProfile string, selectedNetKey string, err error) {
	currentNetKey := defaultNetKey
	if currentNetKey == "" {
		currentNetKey = models.BBS_NETWORK_TAG
	}
	currentNetName := "Nostr BBS"

	for {
		netKey, netName, err := RunNetworkPicker(currentNetKey)
		if err != nil {
			return "", "", err
		}
		currentNetKey = netKey
		currentNetName = netName

		profile, finalNetKey, backToNets, err := RunAccountPickerInNetwork(useTor, currentNetKey, currentNetName)
		if err != nil {
			return "", "", err
		}
		if backToNets {
			continue
		}
		return profile, finalNetKey, nil
	}
}

// RunNetworkPicker presents an interactive TUI screen for Step 1: Network Selection.
func RunNetworkPicker(defaultNetKey string) (selectedNetKey string, selectedNetName string, err error) {
	termState, err := MakeRaw()
	if err != nil {
		return "", "", err
	}
	defer termState.Restore()

	ClearScreen()

	keyChan := make(chan KeyEvent, 32)
	go func() {
		reader := bufio.NewReader(os.Stdin)
		for {
			ev, err := ReadKeyEvent(reader)
			if err != nil {
				time.Sleep(20 * time.Millisecond)
				continue
			}
			keyChan <- ev
		}
	}()

	selIdx := 0
	currentNetKey := defaultNetKey
	if currentNetKey == "" {
		currentNetKey = models.BBS_NETWORK_TAG
	}

	for {
		savedNets := core.ListSavedNetworksGlobal()
		if len(savedNets) == 0 {
			savedNets = []models.SavedNetwork{
				{Name: "Nostr BBS", Key: models.BBS_NETWORK_TAG},
			}
		}

		totalRows := len(savedNets) + 1
		if selIdx >= totalRows {
			selIdx = totalRows - 1
		}
		if selIdx < 0 {
			selIdx = 0
		}

		w, h := GetTermSize()
		if w < 78 {
			w = 78
		}
		if h < 20 {
			h = 20
		}

		bw := 74
		bh := 14 + len(savedNets)
		if bh > h-2 {
			bh = h - 2
		}
		bx := (w - bw) / 2
		by := (h - bh) / 2
		if bx < 1 {
			bx = 1
		}
		if by < 1 {
			by = 1
		}

		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		DrawBox(by, bx, by+bh-1, bx+bw-1, "🌐 STEP 1/2: SELECT NOSTR BBS NETWORK", StyleDialogHeader)

		PrintAt(by+2, bx+3, "Select a network to join or connect a new private network:", StyleDialogBox+Bold)

		rowY := by + 4
		maxNetRows := bh - 7
		for i, sn := range savedNets {
			if i >= maxNetRows {
				break
			}
			icon := "🔒"
			tagDesc := "Secret Network"
			keyShort := sn.Key
			if sn.Key == models.BBS_NETWORK_TAG {
				icon = "🌐"
				tagDesc = "Main Network"
				keyShort = "bbs"
			} else if len(keyShort) > 16 {
				keyShort = keyShort[:8] + "..." + keyShort[len(keyShort)-4:]
			}
			line := fmt.Sprintf("  %s %-18s  [%-14s]  (%s)", icon, sn.Name, tagDesc, keyShort)
			if strings.EqualFold(sn.Key, currentNetKey) || (currentNetKey == "" && i == 0) {
				if i == selIdx {
					line = "▶ " + line[2:]
				}
			} else if i == selIdx {
				line = "▶ " + line[2:]
			}

			style := StyleDialogBox
			if i == selIdx {
				style = BgCyan + Black + Bold
			}
			PrintAt(rowY+i, bx+3, TruncateStr(line, bw-6), style)
		}

		createRowIdx := len(savedNets)
		if createRowIdx < maxNetRows {
			createLine := "  ➕ [+ Enter key and connect another network]"
			if selIdx == createRowIdx {
				createLine = "▶ " + createLine[2:]
			}
			createStyle := BrightGreen + Bold
			if selIdx == createRowIdx {
				createStyle = BgGreen + Black + Bold
			}
			PrintAt(rowY+createRowIdx, bx+3, TruncateStr(createLine, bw-6), createStyle)
		}

		hint := " [↑/↓]Select  [Enter]Choose & continue  [N]New network  [D]Delete "
		PrintAt(by+bh-2, bx+2, TruncateStr(hint, bw-4), StyleDialogHeader)

		ev := <-keyChan

		if ev.Type == KeyRune && ev.Rune == 3 {
			return "", "", errors.New("aborted by user")
		}

		if ev.Type == KeyDown || (ev.Type == KeyRune && (ev.Rune == 'j' || ev.Rune == 'J')) {
			if selIdx < totalRows-1 {
				selIdx++
			}
		} else if ev.Type == KeyUp || (ev.Type == KeyRune && (ev.Rune == 'k' || ev.Rune == 'K')) {
			if selIdx > 0 {
				selIdx--
			}
		} else if ev.Type == KeyEnter {
			if selIdx == len(savedNets) {
				name := InputBox(keyChan, "Connect New Network (1/2)", "Enter a network name (e.g. Team Alpha):", "")
				name = TruncateStr(strings.TrimSpace(name), 32)
				if name == "" {
					continue
				}
				defaultKey := models.GenerateRandomNetworkKey()
				key := InputBox(keyChan, "Connect New Network (2/2)", "Secret key (leave generated 64-char or enter your own):", defaultKey)
				key = models.SanitizeNetworkKey(key)
				if key == "" {
					continue
				}
				core.SaveNetworkGlobal(name, key)
				return key, name, nil
			} else if selIdx >= 0 && selIdx < len(savedNets) {
				return savedNets[selIdx].Key, savedNets[selIdx].Name, nil
			}
		} else if ev.Type == KeyRune && (ev.Rune == 'n' || ev.Rune == 'N') {
			name := InputBox(keyChan, "Connect New Network (1/2)", "Enter a network name (e.g. Team Alpha):", "")
			name = TruncateStr(strings.TrimSpace(name), 32)
			if name == "" {
				continue
			}
			defaultKey := models.GenerateRandomNetworkKey()
			key := InputBox(keyChan, "Connect New Network (2/2)", "Secret key (leave generated 64-char or enter your own):", defaultKey)
			key = models.SanitizeNetworkKey(key)
			if key == "" {
				continue
			}
			core.SaveNetworkGlobal(name, key)
			return key, name, nil
		} else if ev.Type == KeyRune && (ev.Rune == 'd' || ev.Rune == 'D' || ev.Rune == 'x' || ev.Rune == 'X') {
			if selIdx > 0 && selIdx < len(savedNets) {
				targetNet := savedNets[selIdx]
				if targetNet.Key != models.BBS_NETWORK_TAG {
					if ConfirmBox(keyChan, "Remove Network", fmt.Sprintf("Remove network '%s' (%s) from list?", targetNet.Name, targetNet.Key)) {
						core.RemoveSavedNetworkGlobal(targetNet.Key)
						if selIdx > 0 {
							selIdx--
						}
					}
				}
				ClearScreen()
			}
		}
	}
}

// RunAccountPicker presents an interactive TUI screen to select an existing profile, create a new one, or select a network.
func RunAccountPicker(useTor bool, defaultNetKey string) (selectedProfile string, selectedNetKey string, err error) {
	return RunStartupFlow(useTor, defaultNetKey)
}

// RunAccountPickerInNetwork presents Step 2: Account Selection within the chosen network.
func RunAccountPickerInNetwork(useTor bool, currentNetKey, currentNetName string) (selectedProfile string, selectedNetKey string, backToNetworks bool, err error) {
	termState, err := MakeRaw()
	if err != nil {
		return "", "", false, err
	}
	defer termState.Restore()

	ClearScreen()

	keyChan := make(chan KeyEvent, 32)
	go func() {
		reader := bufio.NewReader(os.Stdin)
		for {
			ev, err := ReadKeyEvent(reader)
			if err != nil {
				time.Sleep(20 * time.Millisecond)
				continue
			}
			keyChan <- ev
		}
	}()

	selIdx := 0

	for {
		accounts, _ := core.ListLocalAccounts()
		totalRows := len(accounts) + 1
		if selIdx >= totalRows {
			selIdx = totalRows - 1
		}
		if selIdx < 0 {
			selIdx = 0
		}

		w, h := GetTermSize()
		if w < 78 {
			w = 78
		}
		if h < 20 {
			h = 20
		}

		bw := 74
		bh := 14 + len(accounts)
		if bh > h-2 {
			bh = h - 2
		}
		bx := (w - bw) / 2
		by := (h - bh) / 2
		if bx < 1 {
			bx = 1
		}
		if by < 1 {
			by = 1
		}

		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		DrawBox(by, bx, by+bh-1, bx+bw-1, "👤 STEP 2/2: SELECT USER ACCOUNT", StyleDialogHeader)

		netDisp := "🌐 " + currentNetName
		if currentNetKey != models.BBS_NETWORK_TAG {
			netDisp = fmt.Sprintf("🔒 %s (%s)", currentNetName, currentNetKey)
		}
		PrintAt(by+2, bx+3, fmt.Sprintf("Selected network: %s", netDisp), StyleDialogBox+Bold)
		PrintAt(by+3, bx+3, "Select an account to sign in or create a new one:", StyleDialogBox)

		rowY := by + 5
		maxAccountRows := bh - 8
		for i, acc := range accounts {
			if i >= maxAccountRows {
				break
			}
			icon := "👤"
			netBadge := acc.NetworkName
			if netBadge == "" {
				netBadge = acc.NetworkKey
			}
			npubShort := acc.Npub
			if len(npubShort) > 16 {
				npubShort = npubShort[:10] + "..." + npubShort[len(npubShort)-4:]
			}

			line := fmt.Sprintf("  %s %-16s  %-18s  [%s]", icon, acc.Nickname, npubShort, netBadge)
			if i == selIdx {
				line = "▶ " + line[2:]
			}

			style := StyleDialogBox
			if i == selIdx {
				style = BgCyan + Black + Bold
			}
			PrintAt(rowY+i, bx+3, TruncateStr(line, bw-6), style)
		}

		createRowIdx := len(accounts)
		if createRowIdx < maxAccountRows {
			createLine := "  ✨ [+ Create a new profile in this network]"
			if selIdx == createRowIdx {
				createLine = "▶ " + createLine[2:]
			}
			createStyle := BrightGreen + Bold
			if selIdx == createRowIdx {
				createStyle = BgGreen + Black + Bold
			}
			PrintAt(rowY+createRowIdx, bx+3, TruncateStr(createLine, bw-6), createStyle)
		}

		hint := " [↑/↓]Select  [Enter]Login  [N]Create  [B/W]Switch network  [D]Delete  [Q/Esc]Quit "
		PrintAt(by+bh-2, bx+2, TruncateStr(hint, bw-4), StyleDialogHeader)

		ev := <-keyChan

		if ev.Type == KeyEsc || (ev.Type == KeyRune && (ev.Rune == 'q' || ev.Rune == 'Q' || ev.Rune == 3)) {
			return "", "", true, nil
		}

		if ev.Type == KeyDown || (ev.Type == KeyRune && (ev.Rune == 'j' || ev.Rune == 'J')) {
			if selIdx < totalRows-1 {
				selIdx++
			}
		} else if ev.Type == KeyUp || (ev.Type == KeyRune && (ev.Rune == 'k' || ev.Rune == 'K')) {
			if selIdx > 0 {
				selIdx--
			}
		} else if ev.Type == KeyEnter {
			if selIdx == len(accounts) {
				termState.Restore()
				ClearScreen()
				profName, netKey, err := RunNewUserWizardWithNetwork("", currentNetKey, currentNetName, useTor)
				if err != nil {
					termState, _ = MakeRaw()
					ClearScreen()
					continue
				}
				return profName, netKey, false, nil
			} else if selIdx >= 0 && selIdx < len(accounts) {
				acc := accounts[selIdx]
				return acc.ProfileName, currentNetKey, false, nil
			}
		} else if ev.Type == KeyRune && (ev.Rune == 'n' || ev.Rune == 'N') {
			termState.Restore()
			ClearScreen()
			profName, netKey, err := RunNewUserWizardWithNetwork("", currentNetKey, currentNetName, useTor)
			if err != nil {
				termState, _ = MakeRaw()
				ClearScreen()
				continue
			}
			return profName, netKey, false, nil
		} else if ev.Type == KeyRune && (ev.Rune == 'b' || ev.Rune == 'B' || ev.Rune == 'w' || ev.Rune == 'W') {
			return "", "", true, nil
		} else if ev.Type == KeyRune && (ev.Rune == 'd' || ev.Rune == 'D') {
			if selIdx >= 0 && selIdx < len(accounts) {
				acc := accounts[selIdx]
				if ConfirmBox(keyChan, "Delete Profile", fmt.Sprintf("Delete profile '%s' from this computer?", acc.Nickname)) {
					_ = core.DeleteLocalProfile(acc.ProfileName)
					if selIdx > 0 {
						selIdx--
					}
				}
				ClearScreen()
			}
		}
	}
}
