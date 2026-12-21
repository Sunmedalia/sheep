package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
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

func engineExeName() string {
	if runtime.GOOS == "windows" {
		return "sheep-engine.exe"
	}
	return "sheep-engine"
}

func locateEngineBinary() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exeDir := filepath.Dir(exe)
	name := engineExeName()
	candidates := []string{
		filepath.Join(exeDir, "..", "Resources", name),
		filepath.Join(exeDir, name),
		filepath.Join(exeDir, "..", "..", name),
	}
	for _, c := range candidates {
		if st, serr := os.Stat(c); serr == nil && !st.IsDir() {
			return filepath.Clean(c), nil
		}
	}
	if p, lerr := exec.LookPath(name); lerr == nil {
		return p, nil
	}
	return "", fmt.Errorf("could not locate %s binary alongside %s", name, exe)
}

func startEngine(enginePath, initialDir string) (*exec.Cmd, io.WriteCloser, engineReadyLine, error) {
	cmd := exec.Command(
		enginePath,
		"--desktop-engine",
		"--watch-stdin",
		"--json-ready",
		"--addr", "127.0.0.1:0",
		"--desktop-origin", "wails://localhost,wails://wails.localhost,http://wails.localhost,https://wails.localhost,null",
		initialDir,
	)
	cmd.Stderr = os.Stderr
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, engineReadyLine{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return nil, nil, engineReadyLine{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		return nil, nil, engineReadyLine{}, err
	}

	readyCh := make(chan engineReadyLine, 1)
	errCh := make(chan error, 1)
	go func() {
		reader := bufio.NewReaderSize(stdout, 64*1024)
		for {
			line, rerr := reader.ReadString('\n')
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, `"addr"`) {
				var ready engineReadyLine
				if uerr := json.Unmarshal([]byte(trimmed), &ready); uerr == nil && ready.Addr != "" && ready.Token != "" {
					readyCh <- ready
					// Continue draining stdout without line-length limits.
					_, _ = io.Copy(io.Discard, reader)
					return
				}
			}
			if rerr != nil {
				if rerr == io.EOF {
					errCh <- fmt.Errorf("sheep-engine exited before reporting ready state")
				} else {
					errCh <- rerr
				}
				return
			}
		}
	}()

	select {
	case ready := <-readyCh:
		return cmd, stdinPipe, ready, nil
	case err := <-errCh:
		_ = stdinPipe.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, nil, engineReadyLine{}, err
	case <-time.After(15 * time.Second):
		_ = stdinPipe.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, nil, engineReadyLine{}, fmt.Errorf("timed out waiting for sheep-engine startup")
	}
}

func stopEngine(cmd *exec.Cmd, stdinPipe io.WriteCloser) {
	if stdinPipe != nil {
		_ = stdinPipe.Close()
	}
	if cmd == nil || cmd.Process == nil {
		return
	}
	if runtime.GOOS != "windows" {
		_ = cmd.Process.Signal(os.Interrupt)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

func decodeLimitedJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	return dec.Decode(dst)
}

func main() {
	if err := runApp(); err != nil {
		log.Fatal(err)
	}
}

func runApp() error {
	enginePath, err := locateEngineBinary()
	if err != nil {
		return fmt.Errorf("locate engine: %w", err)
	}
	initialDir := resolveInitialDir()
	engineCmd, stdinPipe, ready, err := startEngine(enginePath, initialDir)
	if err != nil {
		return fmt.Errorf("start sheep-engine: %w", err)
	}
	defer stopEngine(engineCmd, stdinPipe)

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
				if r.Method != http.MethodPost {
					http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
					return
				}
				var body struct {
					IsLight bool `json:"isLight"`
				}
				if derr := decodeLimitedJSON(w, r, &body); derr != nil {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid JSON body"})
					return
				}
				setNativeAppearance(body.IsLight)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
				return
			case "/__dodo_desktop/badge":
				if r.Method != http.MethodPost {
					http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
					return
				}
				var body struct {
					Count int `json:"count"`
				}
				if derr := decodeLimitedJSON(w, r, &body); derr != nil {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid JSON body"})
					return
				}
				setDockBadge(body.Count)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
				return
			case "/__dodo_desktop/open-external":
				if r.Method != http.MethodPost {
					http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
					return
				}
				var body struct {
					URL string `json:"url"`
				}
				if derr := decodeLimitedJSON(w, r, &body); derr != nil {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid JSON body"})
					return
				}
				u := strings.TrimSpace(body.URL)
				if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "only http and https URLs are allowed"})
					return
				}
				if berr := app.Browser.OpenURL(u); berr != nil {
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": berr.Error()})
					return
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
				if derr := decodeLimitedJSON(w, r, &body); derr != nil {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid JSON body"})
					return
				}
				p := strings.TrimSpace(body.Path)
				if p == "" {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "path is required"})
					return
				}
				if _, serr := os.Stat(p); serr != nil {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": serr.Error()})
					return
				}
				if rerr := revealInFinder(p); rerr != nil {
					w.WriteHeader(http.StatusInternalServerError)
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
	if desktopCfg.SupportsLiquidGlass {
		glassMenu.Add("Liquid Glass").OnClick(func(*application.Context) { emitAction("material:liquid-glass") })
	}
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

	return app.Run()
}
