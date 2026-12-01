package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

// browserSession manages a minimal local headless Chromium session via go-rod,
// retained specifically for VisitPerformanceTool dashboard screenshot capture.
type browserSession struct {
	mu         sync.Mutex
	browser    *rod.Browser
	launcher   *launcher.Launcher
	page       *rod.Page
	currentURL string
	lastUsed   time.Time
}

var globalBrowserSession = &browserSession{}

func (s *browserSession) GetPage(ctx context.Context, targetURL string, waitSeconds int, forceReload bool) (*rod.Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.lastUsed = time.Now()

	// 1. Launch local headless Chromium if not already running
	if s.browser == nil {
		l := launcher.New().
			Headless(true).
			NoSandbox(true).
			Leakless(false).
			Set("disable-gpu").
			Set("disable-dev-shm-usage").
			Set("disable-software-rasterizer").
			Set("renderer-process-limit", "2").
			Set("js-flags", "--max-old-space-size=256").
			Set("disable-extensions").
			Set("disable-background-networking").
			Set("disable-sync").
			Set("mute-audio").
			Set("no-first-run").
			Set("no-default-browser-check")

		if bin := findLocalBrowserBinary(); bin != "" {
			l.Bin(bin)
		}

		controlURL, errLaunch := l.Launch()
		if errLaunch != nil {
			// Retry without leakless supervisor if failed
			l = l.Leakless(false)
			controlURL, errLaunch = l.Launch()
			if errLaunch != nil {
				return nil, fmt.Errorf("gagal menjalankan browser: %w", errLaunch)
			}
		}
		s.launcher = l

		bInst := rod.New().ControlURL(controlURL).Context(context.Background())
		if errConn := bInst.Connect(); errConn != nil {
			l.Kill()
			l.Cleanup()
			s.launcher = nil
			return nil, fmt.Errorf("gagal terhubung ke browser: %w", errConn)
		}
		s.browser = bInst
	}

	// 2. Verify page responsiveness
	if s.page != nil {
		_, errCheck := s.page.Eval("() => 1")
		if errCheck != nil {
			_ = s.page.Close()
			s.page = nil
			s.currentURL = ""
		}
	}

	// Create new page if needed
	if s.page == nil {
		p, err := s.browser.Page(proto.TargetCreateTarget{URL: ""})
		if err != nil {
			return nil, fmt.Errorf("gagal membuat tab browser: %w", err)
		}
		_ = p.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
			Width:             1280,
			Height:            800,
			DeviceScaleFactor: 1,
			Mobile:            false,
		})
		s.page = p
		s.currentURL = ""
	}

	timeoutDur := time.Duration(waitSeconds+15) * time.Second
	pTimeout := s.page.Timeout(timeoutDur)

	// 3. Navigate if requested
	needNavigate := false
	if targetURL != "" {
		if s.currentURL == "" || forceReload || !strings.EqualFold(s.currentURL, targetURL) {
			needNavigate = true
		}
	}

	if needNavigate {
		if err := pTimeout.Navigate(targetURL); err != nil {
			return nil, fmt.Errorf("gagal membuka URL %s: %w", targetURL, err)
		}
		_ = pTimeout.WaitLoad()
		time.Sleep(time.Duration(waitSeconds) * time.Second)
		s.currentURL = targetURL
	}

	return pTimeout, nil
}

func (s *browserSession) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.page != nil {
		_ = s.page.Close()
		s.page = nil
	}
	if s.browser != nil {
		_ = s.browser.Close()
		s.browser = nil
	}
	if s.launcher != nil {
		s.launcher.Kill()
		s.launcher.Cleanup()
		s.launcher = nil
	}
	s.currentURL = ""
}

// cleanupOldScreenshots removes old screenshot files exceeding maxAge
func cleanupOldScreenshots(dir string, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

func findLocalBrowserBinary() string {
	var candidates []string

	if runtime.GOOS == "windows" {
		candidates = []string{
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files\BraveSoftware\Brave-Browser\Application\brave.exe`,
		}
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			candidates = append(candidates,
				filepath.Join(localApp, `Microsoft\Edge\Application\msedge.exe`),
				filepath.Join(localApp, `Google\Chrome\Application\chrome.exe`),
				filepath.Join(localApp, `BraveSoftware\Brave-Browser\Application\brave.exe`),
			)
		}
	} else {
		candidates = []string{
			"google-chrome",
			"google-chrome-stable",
			"chromium-browser",
			"chromium",
			"microsoft-edge",
			"brave-browser",
			"/usr/bin/google-chrome",
			"/usr/bin/chromium",
			"/usr/bin/chromium-browser",
		}
	}

	for _, p := range candidates {
		if runtime.GOOS == "windows" {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		} else {
			if path, err := exec.LookPath(p); err == nil {
				return path
			}
		}
	}

	return ""
}
