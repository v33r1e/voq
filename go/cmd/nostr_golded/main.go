package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/gui"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/security"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/tui"
	"nostr_bbs/pkg/updater"
)

func init() {
	runtime.LockOSThread()
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func extractDeepLinkArg(args []string) string {
	for _, a := range args {
		trimmed := strings.TrimSpace(a)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "voq://") || (strings.HasPrefix(lower, "https://") && strings.Contains(trimmed, "#")) {
			return trimmed
		}
	}
	return ""
}

func isFlagPassed(name string) bool {
	found := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

func main() {
	runtime.LockOSThread()
	security.InitStartupHardening()
	security.EnableAntiDebug()

	profileFlag := flag.String("profile", "", "Nostr profile name (e.g. my_nick)")
	flag.StringVar(profileFlag, "p", "", "Nostr profile name (e.g. my_nick)")
	netFlag := flag.String("net", "", "Ecosystem / Network Key (e.g. nostr_bbs_network_v1)")
	flag.StringVar(netFlag, "network", "", "Ecosystem / Network Key (e.g. nostr_bbs_network_v1)")
	areaFlag := flag.String("area", "", "Default echo conference name (e.g. EN.VOQ.GENERAL)")
	torFlag := flag.Bool("tor", false, "Enable mandatory Tor routing")
	logFlag := flag.Bool("l", false, "Enable verbose logging to stdout")
	flag.BoolVar(logFlag, "log", false, "Enable verbose logging to stdout")
	newFlag := flag.Bool("new", false, "Create a new Nostr BBS user")
	helpFlag := flag.Bool("help", false, "Show command help")
	flag.BoolVar(newFlag, "n", false, "Create a new Nostr BBS user")
	flag.BoolVar(helpFlag, "h", false, "Show command help")

	guiFlag := flag.Bool("gui", false, "Launch graphical interface (Modern Dark GUI)")
	flag.BoolVar(guiFlag, "g", false, "Launch graphical interface (Modern Dark GUI)")
	tuiFlag := flag.Bool("tui", false, "Launch terminal interface (TUI, default)")
	flag.BoolVar(tuiFlag, "t", false, "Launch terminal interface (TUI, default)")
	langFlag := flag.String("lang", "", "GUI language (e.g. en, ru, zh, es, de, pt, fa)")
	flag.StringVar(langFlag, "language", "", "GUI language (e.g. en, ru, zh, es, de, pt, fa)")
	soundtestFlag := flag.Bool("soundtest", false, "Enable sound test mode (Echo auto-answer in GUI)")
	testNetFlag := flag.Bool("test-network", false, "Use test network NOSTR.BBS (nostr_bbs_network_v1)")
	flag.BoolVar(testNetFlag, "nostr-bbs", false, "Use test network NOSTR.BBS (nostr_bbs_network_v1)")

	flag.Parse()
	initialDeepLink := extractDeepLinkArg(flag.Args())

	releaseMutex := registerAppMutex()
	defer releaseMutex()

	if *testNetFlag || strings.EqualFold(strings.TrimSpace(os.Getenv("NOSTR_BBS_CHANNEL")), "test") {
		models.BuildChannel = models.BuildChannelTest
	}

	if *langFlag != "" {
		os.Setenv("NOSTR_BBS_LANG", strings.ToLower(strings.TrimSpace(*langFlag)))
	}

	if *logFlag {
		logger.EnableConsole(true)
		logger.Log("MAIN", "Verbose console logging enabled (-l)")
	}

	if *helpFlag {
		fmt.Println("VOQ — Voice Over Quantum (Go Native Edition)")
		fmt.Println("Usage:")
		fmt.Println("  voq [options] [voq://...]")
		fmt.Println("\nOptions:")
		fmt.Println("  -g, --gui             Launch graphical interface (Modern Dark GUI)")
		fmt.Println("  -t, --tui             Launch terminal interface (TUI)")
		fmt.Println("  --lang <code>         Interface language (e.g. en, ru, zh, es, de, pt, fa)")
		fmt.Println("  -l, --log             Enable verbose console logging (stdout)")
		fmt.Println("  -n, --new             Launch new user creation wizard")
		fmt.Println("  -p, --profile <name>  Start with the specified profile (e.g. my_nick)")
		fmt.Println("  --net <key>           Ecosystem / Network Key (default: nostr_bbs_network_v1)")
		fmt.Println("  --area <name>         Open the specified echo conference (e.g. EN.VOQ.GENERAL)")
		fmt.Println("  --tor                 Enable anonymous routing via Tor")
		fmt.Println("  --soundtest           Enable sound test mode (Echo auto-answer in GUI)")
		fmt.Println("  -h, --help            Show this help")
		os.Exit(0)
	}

	if dataDir, err := storage.ResolveDefaultDesktopDataDir(); err == nil && dataDir != "" {
		isTestChannel := strings.EqualFold(strings.TrimSpace(models.BuildChannel), models.BuildChannelTest)
		if !isTestChannel && !storage.IsDataDirInitialized(dataDir) {
			exePath, _ := os.Executable()
			if legacySrc := storage.FindLegacyDesktopSourceDir(runtime.GOOS, exePath); legacySrc != "" {
				if migrated, mErr := storage.MigrateLegacyDataDir(legacySrc, dataDir); mErr != nil {
					logger.Log("MAIN", "Legacy data migration warning (%s -> %s): %v", legacySrc, dataDir, mErr)
				} else if migrated {
					logger.Log("MAIN", "Migrated legacy user data from %s to %s", legacySrc, dataDir)
				}
			}
		}
		if err := storage.EnsureDesktopDataDir(dataDir); err == nil {
			storage.SetBaseDataDir(dataDir)
			updater.CleanupLegacyUpdateFiles("")
			updater.CleanupStagedUpdates(dataDir)
			if strings.TrimSpace(os.Getenv("NOSTR_BBS_LOG_DIR")) == "" {
				_ = os.Setenv("NOSTR_BBS_LOG_DIR", dataDir)
			}
			if runtime.GOOS == "windows" {
				if strings.TrimSpace(os.Getenv("WEBVIEW2_USER_DATA_FOLDER")) == "" {
					wv2Dir := filepath.Join(dataDir, "webview2")
					_ = os.MkdirAll(wv2Dir, 0700)
					_ = os.Setenv("WEBVIEW2_USER_DATA_FOLDER", wv2Dir)
				}
			}
		}
	}

	// Ensure all local profile databases in the active base data directory are encrypted.
	go func() {
		_, _ = storage.EnsureAllLocalDatabasesEncrypted(storage.GetBaseDataDir())
	}()

	defaultLinuxGUI := runtime.GOOS == "linux" && gui.IsGUISupported() && (os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "")
	defaultDarwinGUI := runtime.GOOS == "darwin" && gui.IsGUISupported()
	defaultWindowsGUI := runtime.GOOS == "windows" && gui.IsGUISupported()
	isGUI := *guiFlag || strings.Contains(strings.ToLower(os.Args[0]), "gui") || defaultLinuxGUI || defaultDarwinGUI || defaultWindowsGUI
	if *tuiFlag {
		isGUI = false
	}
	logger.Log("MAIN", "isGUI = %v, guiFlag = %v, tuiFlag = %v, soundtest = %v", isGUI, *guiFlag, *tuiFlag, *soundtestFlag)

	if isGUI {
		baseDir := storage.GetBaseDataDir()
		if initialDeepLink != "" && tryForwardDeepLinkToRunningInstance(baseDir, initialDeepLink) {
			logger.Log("MAIN", "Forwarded deep link to running VOQ instance; exiting secondary process.")
			os.Exit(0)
		}
		stopIPC := startDeepLinkIPCListener(baseDir, func(uri string) {
			logger.Log("MAIN", "Received deep link via single-instance IPC: %s", uri)
			gui.EnqueueDeepLink(uri)
		})
		defer stopIPC()
		if initialDeepLink != "" {
			gui.EnqueueDeepLink(initialDeepLink)
		}
	} else if initialDeepLink != "" {
		tui.SetInitialDeepLink(initialDeepLink)
	}

	profileSpecified := isFlagPassed("profile") || isFlagPassed("p")
	logger.Log("MAIN", "profileSpecified = %v", profileSpecified)

	if *newFlag {
		profName, profNet, err := tui.RunNewUserWizard("", *torFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Registration cancelled: %v\n", err)
			os.Exit(1)
		}
		*profileFlag = profName
		if profNet != "" && *netFlag == "" {
			*netFlag = profNet
		}
	} else if profileSpecified && *profileFlag != "" {
		if err := models.ValidateProfileName(*profileFlag); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		logger.Log("MAIN", "Explicit profile specified: %s", *profileFlag)
		netKey := *netFlag
		if netKey == "" {
			netKey = "nostr_bbs_network_v1"
		}
		netDir := storage.GetNetworkStorageDir(netKey)
		cfgFile := filepath.Join(netDir, fmt.Sprintf("nostr_%s.json", *profileFlag))
		legacyCfg := filepath.Join(storage.GetBaseDataDir(), fmt.Sprintf("nostr_%s.json", *profileFlag))
		dbFile := storage.ResolveProfileDBPath(netDir, *profileFlag)
		if !fileExists(cfgFile) && !fileExists(legacyCfg) && !fileExists(dbFile) {
			profName, _, err := tui.RunNewUserWizard(*profileFlag, *torFlag)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Registration cancelled: %v\n", err)
				os.Exit(1)
			}
			*profileFlag = profName
		}
	} else {
		// No -p flag specified: Account Selection
		if !isGUI {
			logger.Log("MAIN", "Starting TUI Account Picker...")
			chosenProfile, chosenNet, err := tui.RunAccountPicker(*torFlag, *netFlag)
			if err != nil {
				fmt.Println("\nExiting Nostr BBS.")
				os.Exit(0)
			}
			if err := models.ValidateProfileName(chosenProfile); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			*profileFlag = chosenProfile
			if chosenNet != "" && !isFlagPassed("net") && !isFlagPassed("network") {
				*netFlag = chosenNet
			}
		} else {
			logger.Log("MAIN", "Listing local accounts for GUI startup...")
			lastProf, lastNet := storage.GetLastSession()
			if lastProf != "" && !models.IsReservedProfileName(lastProf) {
				*profileFlag = lastProf
				if *netFlag == "" {
					*netFlag = lastNet
				}
				logger.Log("MAIN", "Restored last active session: profile=%s, net=%s", *profileFlag, *netFlag)
			} else {
				accounts, _ := storage.ListLocalAccounts()
				validAccounts := make([]models.LocalAccount, 0, len(accounts))
				for _, acc := range accounts {
					if !models.IsReservedProfileName(acc.ProfileName) {
						validAccounts = append(validAccounts, acc)
					}
				}
				logger.Log("MAIN", "Found %d valid local accounts (filtered from %d)", len(validAccounts), len(accounts))
				if len(validAccounts) > 0 {
					*profileFlag = validAccounts[0].ProfileName
					if validAccounts[0].NetworkKey != "" && *netFlag == "" {
						*netFlag = validAccounts[0].NetworkKey
					}
				} else {
					// No valid user profiles exist: launch GUI in unauthenticated onboarding mode
					// so the user MUST create or import a named profile (never create "default").
					logger.Log("MAIN", "No valid local accounts found in GUI mode; launching unauthenticated onboarding flow...")
					*profileFlag = ""
				}
			}
		}
	}

	if *netFlag == "" {
		*netFlag = "nostr_bbs_network_v1"
	}

	var c *client.NostrClient
	var err error
	if *profileFlag == "" && isGUI {
		c = client.NewUnauthenticatedClient(*netFlag, *torFlag)
	} else {
		if err := models.ValidateProfileName(*profileFlag); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		logger.Log("MAIN", "Initializing NostrClient (profile=%s, net=%s, tor=%v)...", *profileFlag, *netFlag, *torFlag)
		c, err = client.NewNostrClientWithNetwork(*profileFlag, *areaFlag, *torFlag, *netFlag)
		if err != nil {
			if errors.Is(err, storage.ErrDatabaseKeyMismatch) && !isGUI {
				termState, tErr := tui.MakeRaw()
				if tErr == nil {
					keyChan := make(chan tui.KeyEvent, 16)
					go func() {
						buf := make([]byte, 32)
						for {
							n, rErr := os.Stdin.Read(buf)
							if rErr != nil || n <= 0 {
								break
							}
							for _, ev := range tui.ParseKeyEvents(buf[:n]) {
								keyChan <- ev
							}
						}
					}()
					choice := tui.KeyMismatchDialog(keyChan, *profileFlag, err)
					termState.Restore()
					tui.RestoreScreen()
					if choice == "recreate" {
						if rErr := storage.RecreateProfileDatabase(*profileFlag, *netFlag); rErr == nil {
							c, err = client.NewNostrClientWithNetwork(*profileFlag, *areaFlag, *torFlag, *netFlag)
						}
					} else if choice == "new_key" {
						if _, kErr := storage.ResetDatabaseMasterKey(*profileFlag, *netFlag); kErr == nil {
							c, err = client.NewNostrClientWithNetwork(*profileFlag, *areaFlag, *torFlag, *netFlag)
						}
					}
				}
			}
			if err != nil {
				if isGUI {
					logger.Log("MAIN", "Failed to auto-open profile %s (%v); falling back to GUI account picker", *profileFlag, err)
					*profileFlag = ""
					c = client.NewUnauthenticatedClient(*netFlag, *torFlag)
				} else {
					logger.Log("MAIN", "Client initialization error: %v", err)
					fmt.Fprintf(os.Stderr, "Client initialization error: %v\n", err)
					os.Exit(1)
				}
			}
		}
		if *profileFlag != "" {
			storage.SaveLastSession(*profileFlag, *netFlag)
		}
	}
	c.SoundTestAllowed = *soundtestFlag
	defer c.Close()
	logger.Log("MAIN", "NostrClient initialized successfully (soundtest=%v)", c.SoundTestAllowed)

	if isGUI {
		startupPicker := !profileSpecified || *profileFlag == ""
		logger.Log("MAIN", "Launching gui.RunGUIWithOptions (startupPicker=%v)...", startupPicker)
		if err := gui.RunGUIWithOptions(c, startupPicker); err != nil {
			logger.Log("MAIN", "GUI launch error: %v", err)
			fmt.Fprintf(os.Stderr, "GUI launch error: %v\n", err)
			os.Exit(1)
		}
	} else {
		logger.Log("MAIN", "Launching tui.RunTUI...")
		if err := tui.RunTUI(c); err != nil {
			logger.Log("MAIN", "TUI error: %v", err)
			fmt.Fprintf(os.Stderr, "TUI error: %v\n", err)
			os.Exit(1)
		}
	}
}
