package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type desktopConfigDTO struct {
	IsDesktop           bool   `json:"isDesktop"`
	Platform            string `json:"platform"`
	BaseURL             string `json:"baseUrl"`
	WSBaseURL           string `json:"wsBaseUrl"`
	Token               string `json:"token"`
	SupportsLiquidGlass bool   `json:"supportsLiquidGlass"`
}

type engineReadyLine struct {
	Addr             string `json:"addr"`
	Token            string `json:"token"`
	DefaultProjectID string `json:"defaultProjectId"`
}

func resolveInitialDir() string {
	if len(os.Args) > 1 {
		cand := strings.TrimSpace(os.Args[1])
		if cand != "" && !strings.HasPrefix(cand, "-") {
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				if abs, aerr := filepath.Abs(cand); aerr == nil {
					return abs
				}
				return cand
			}
		}
	}
	cwd, err := os.Getwd()
	if err == nil && cwd != "" && cwd != "/" && !strings.Contains(cwd, ".app/Contents") {
		return cwd
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return "."
}

func locateEngineBinary() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exeDir := filepath.Dir(exe)
	candidates := []string{
		filepath.Join(exeDir, "..", "Resources", "sheep-engine"),
		filepath.Join(exeDir, "sheep-engine"),
		filepath.Join(exeDir, "..", "Resources", "dodo-engine"),
		filepath.Join(exeDir, "dodo-engine"),
		filepath.Join(exeDir, "dodo"),
		filepath.Join(exeDir, "..", "..", "dodo"),
	}
	for _, c := range candidates {
		if st, serr := os.Stat(c); serr == nil && !st.IsDir() {
			return filepath.Clean(c), nil
		}
	}
	if p, lerr := exec.LookPath("dodo"); lerr == nil {
		return p, nil
	}
	return "", fmt.Errorf("could not locate sheep-engine binary alongside %s", exe)
}

func startEngine(enginePath, initialDir string) (*exec.Cmd, engineReadyLine, error) {
	cmd := exec.Command(
		enginePath,
		"--desktop-engine",
		"--no-daemon",
		"--multi-direct",
		"--json-ready",
		"--addr", "127.0.0.1:0",
		"--desktop-origin", "wails://localhost,wails://wails.localhost,http://wails.localhost,https://wails.localhost,null",
		initialDir,
	)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, engineReadyLine{}, err
	}
	if err := cmd.Start(); err != nil {
		return nil, engineReadyLine{}, err
	}

	readyCh := make(chan engineReadyLine, 1)
	errCh := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if strings.HasPrefix(line, "{") && strings.Contains(line, `"addr"`) {
				var ready engineReadyLine
				if uerr := json.Unmarshal([]byte(line), &ready); uerr == nil && ready.Addr != "" && ready.Token != "" {
					readyCh <- ready
					// Continue draining stdout to avoid blocking child process writes.
					for scanner.Scan() {
					}
					return
				}
			}
		}
		if serr := scanner.Err(); serr != nil {
			errCh <- serr
		} else {
			errCh <- fmt.Errorf("sheep-engine exited before reporting ready state")
		}
	}()

	select {
	case ready := <-readyCh:
		return cmd, ready, nil
	case err := <-errCh:
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, engineReadyLine{}, err
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, engineReadyLine{}, fmt.Errorf("timed out waiting for sheep-engine startup")
	}
}

func main() {
	enginePath, err := locateEngineBinary()
	if err != nil {
		log.Fatalf("locate engine: %v", err)
	}
	initialDir := resolveInitialDir()
	engineCmd, ready, err := startEngine(enginePath, initialDir)
	if err != nil {
		log.Fatalf("start sheep-engine: %v", err)
	}
	defer func() {
		if engineCmd.Process != nil {
			_ = engineCmd.Process.Signal(os.Interrupt)
			done := make(chan struct{})
			go func() {
				_ = engineCmd.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				_ = engineCmd.Process.Kill()
				<-done
			}
		}
	}()

	baseURL := "http://" + ready.Addr
	wsBaseURL := "ws://" + ready.Addr

	webFS := frontendAssetsFS()
	fileServer := http.FileServer(http.FS(webFS))

	desktopCfg := desktopConfigDTO{
		IsDesktop:           true,
		Platform:            runtime.GOOS,
		BaseURL:             baseURL,
		WSBaseURL:           wsBaseURL,
		Token:               ready.Token,
		SupportsLiquidGlass: runtime.GOOS == "darwin",
	}

	var app *application.App
	var mainWin *application.WebviewWindow

	emitAction := func(action string) {
		if mainWin == nil {
			return
		}
		js := fmt.Sprintf(`window.dispatchEvent(new CustomEvent('dodo-desktop-action', { detail: %q }));`, action)
		mainWin.ExecJS(js)
	}

	assetHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/__dodo_desktop/") {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			switch r.URL.Path {
			case "/__dodo_desktop/config":
				_ = json.NewEncoder(w).Encode(desktopCfg)
				return
			case "/__dodo_desktop/pick-folder":
				if r.Method != http.MethodPost {
					http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
					return
				}
				dlg := app.Dialog.OpenFile().
					SetTitle("Open Project Folder").
					CanChooseDirectories(true).
					CanChooseFiles(false)
				if mainWin != nil {
					dlg.AttachToWindow(mainWin)
				}
				selected, derr := dlg.PromptForSingleSelection()
				if derr != nil {
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": derr.Error()})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "path": selected})
				return
			case "/__dodo_desktop/appearance":
				var body struct {
					IsLight bool `json:"isLight"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				setNativeAppearance(body.IsLight)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
				return
			case "/__dodo_desktop/badge":
				var body struct {
					Count int `json:"count"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				setDockBadge(body.Count)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
				return
			case "/__dodo_desktop/material":
				var body struct {
					Material string `json:"material"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "material": body.Material})
				return
			case "/__dodo_desktop/open-external":
				var body struct {
					URL string `json:"url"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				u := strings.TrimSpace(body.URL)
				if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
					_ = app.Browser.OpenURL(u)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
				return
			case "/__dodo_desktop/reveal-in-finder":
				if r.Method != http.MethodPost {
					http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
					return
				}
				var body struct {
					Path string `json:"path"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				p := strings.TrimSpace(body.Path)
				if p == "" {
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "path is required"})
					return
				}
				if _, serr := os.Stat(p); serr != nil {
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": serr.Error()})
					return
				}
				if rerr := revealInFinder(p); rerr != nil {
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": rerr.Error()})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
				return
			default:
				http.NotFound(w, r)
				return
			}
		}
		clean := path.Clean("/" + r.URL.Path)
		if clean == "/" {
			clean = "/index.html"
		}
		rel := strings.TrimPrefix(clean, "/")
		if info, serr := fs.Stat(webFS, rel); serr == nil && !info.IsDir() {
			if strings.HasPrefix(rel, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			fileServer.ServeHTTP(w, r)
			return
		}
		data, rerr := fs.ReadFile(webFS, "index.html")
		if rerr != nil {
			http.Error(w, "desktop UI index not found", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(data)
	})

	app = application.New(application.Options{
		Name:        "Sheep",
		Description: "Sheep Multi-Agent Developer Studio",
		Assets: application.AssetOptions{
			Handler: assetHandler,
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})

	// Native macOS menu bar (Copy/Paste/Undo/Redo + studio shortcuts).
	menu := app.NewMenu()
	if runtime.GOOS == "darwin" {
		appMenu := menu.AddSubmenu("Sheep")
		appMenu.AddRole(application.About)
		appMenu.AddSeparator()
		appMenu.Add("Settings…").SetAccelerator("CmdOrCtrl+,").OnClick(func(*application.Context) { emitAction("open-settings") })
		appMenu.AddSeparator()
		appMenu.AddRole(application.Hide)
		appMenu.AddRole(application.HideOthers)
		appMenu.AddRole(application.UnHide)
		appMenu.AddSeparator()
		appMenu.AddRole(application.Quit)
	}
	fileMenu := menu.AddSubmenu("File")
	fileMenu.Add("Open Project Folder…").SetAccelerator("CmdOrCtrl+O").OnClick(func(*application.Context) { emitAction("open-folder") })
	fileMenu.Add("New Workspace").SetAccelerator("CmdOrCtrl+N").OnClick(func(*application.Context) { emitAction("new-workspace") })
	fileMenu.AddSeparator()
	fileMenu.Add("Save Session Snapshot").SetAccelerator("CmdOrCtrl+S").OnClick(func(*application.Context) { emitAction("save-session") })
	fileMenu.Add("Restore Session Snapshot").OnClick(func(*application.Context) { emitAction("restore-session") })
	fileMenu.AddSeparator()
	fileMenu.AddRole(application.CloseWindow)

	menu.AddRole(application.EditMenu)

	viewMenu := menu.AddSubmenu("View")
	viewMenu.Add("Command Palette…").SetAccelerator("CmdOrCtrl+K").OnClick(func(*application.Context) { emitAction("command-palette") })
	viewMenu.Add("Quick Open File…").SetAccelerator("CmdOrCtrl+P").OnClick(func(*application.Context) { emitAction("quick-open") })
	viewMenu.Add("Toggle Sidebar").SetAccelerator("CmdOrCtrl+B").OnClick(func(*application.Context) { emitAction("toggle-sidebar") })
	viewMenu.AddSeparator()
	viewMenu.Add("Project Scripts").SetAccelerator("Alt+R").OnClick(func(*application.Context) { emitAction("open-scripts") })
	viewMenu.Add("Tasks & Worktrees").SetAccelerator("Alt+T").OnClick(func(*application.Context) { emitAction("open-tasks") })
	viewMenu.Add("Floating Terminal").SetAccelerator("Alt+Space").OnClick(func(*application.Context) { emitAction("toggle-floating") })
	viewMenu.AddSeparator()
	glassMenu := viewMenu.AddSubmenu("Glass Material")
	glassMenu.Add("Liquid Glass").OnClick(func(*application.Context) { emitAction("material:liquid-glass") })
	glassMenu.Add("Frosted").OnClick(func(*application.Context) { emitAction("material:frosted") })
	glassMenu.Add("Solid").OnClick(func(*application.Context) { emitAction("material:solid") })
	viewMenu.AddSeparator()
	viewMenu.Add("Toggle Zen Mode").OnClick(func(*application.Context) { emitAction("toggle-zen") })
	viewMenu.AddRole(application.ToggleFullscreen)

	menu.AddRole(application.WindowMenu)
	app.Menu.SetApplicationMenu(menu)

	mainWin = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "Sheep",
		Width:            1440,
		Height:           900,
		MinWidth:         960,
		MinHeight:        620,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		URL:              "/",
		Mac: application.MacWindow{
			Backdrop:                application.MacBackdropLiquidGlass,
			TitleBar:                application.MacTitleBarHiddenInset,
			InvisibleTitleBarHeight: 52,
			Appearance:              application.NSAppearanceNameDarkAqua,
			LiquidGlass: application.MacLiquidGlass{
				Style:    application.LiquidGlassStyleDark,
				Material: application.NSVisualEffectMaterialSidebar,
			},
		},
		Windows: application.WindowsWindow{
			BackdropType: application.Mica,
		},
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
