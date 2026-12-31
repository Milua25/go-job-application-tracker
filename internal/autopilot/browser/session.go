package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// ExpandProfileDir resolves a configured Chrome profile directory. An empty
// string disables persistence (temporary profile per session).
func ExpandProfileDir(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", nil
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		if dir == "~" {
			dir = home
		} else {
			dir = filepath.Join(home, dir[2:])
		}
	}
	return filepath.Abs(dir)
}

// Session manages one lazy-launched visible Chrome window shared across a
// review run. Each approved job opens in its own tab; closing a Page closes
// only that tab and any child tabs it spawned.
type Session struct {
	rootCtx    context.Context
	profileDir string

	mu         sync.Mutex
	browserCtx context.Context
	cancel     context.CancelFunc
	keeperID   target.ID
}

// NewSession returns a Session that will launch Chrome on first Open.
// If profileDir is non-empty, Chrome uses that persistent user data directory.
func NewSession(ctx context.Context, profileDir string) *Session {
	return &Session{
		rootCtx:    ctx,
		profileDir: profileDir,
	}
}

func (s *Session) ensureStarted() error {
	if s.browserCtx != nil {
		checkCtx, done := context.WithTimeout(s.browserCtx, 2*time.Second)
		_, err := chromedp.Targets(checkCtx)
		done()
		if err == nil {
			return nil
		}
		// User closed the browser window; reset and relaunch cleanly.
		s.resetLocked()
	}

	opts := append([]chromedp.ExecAllocatorOption(nil), chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts, chromedp.VisibleWindow)

	var absProfile string
	if strings.TrimSpace(s.profileDir) != "" {
		var err error
		absProfile, err = ExpandProfileDir(s.profileDir)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(absProfile, 0o700); err != nil {
			return fmt.Errorf("create Chrome profile directory %s: %w", absProfile, err)
		}
		opts = append(opts, chromedp.UserDataDir(absProfile))
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(s.rootCtx, opts...)
	bCtx, bCancel := chromedp.NewContext(allocCtx)
	if err := chromedp.Do(bCtx); err != nil {
		bCancel()
		allocCancel()
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("Google Chrome is not installed")
		}
		if absProfile != "" {
			return fmt.Errorf("start Chrome (profile %s — close any other Chrome window using this profile): %w", absProfile, err)
		}
		return fmt.Errorf("start Chrome: %w", err)
	}

	var keeperID target.ID
	if c := chromedp.FromContext(bCtx); c != nil && c.Target != nil {
		keeperID = c.Target.TargetID
	}
	s.browserCtx = bCtx
	s.keeperID = keeperID
	s.cancel = func() {
		bCancel()
		allocCancel()
	}
	return nil
}

func (s *Session) resetLocked() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.browserCtx = nil
	s.keeperID = ""
}

// Open opens link in a new tab of the shared Chrome window, launching or
// relaunching Chrome as needed.
func (s *Session) Open(_ context.Context, link string) (*Page, error) {
	targetURL, err := applicationURL(link)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureStarted(); err != nil {
		return nil, err
	}

	openTab := func() (context.Context, context.CancelFunc, map[target.ID]bool, error) {
		infos, err := chromedp.Targets(s.browserCtx)
		if err != nil {
			return nil, nil, nil, err
		}
		pre := make(map[target.ID]bool, len(infos))
		for _, info := range infos {
			if info.Type == "page" {
				pre[info.TargetID] = true
			}
		}
		tabCtx, tabCancel := chromedp.NewContext(s.browserCtx)
		if err := chromedp.Do(tabCtx); err != nil {
			tabCancel()
			return nil, nil, nil, err
		}
		return tabCtx, tabCancel, pre, nil
	}

	tabCtx, tabCancel, preExisting, err := openTab()
	if err != nil {
		// Retry once after relaunching if the window closed between checks.
		s.resetLocked()
		if startErr := s.ensureStarted(); startErr != nil {
			return nil, startErr
		}
		tabCtx, tabCancel, preExisting, err = openTab()
		if err != nil {
			return nil, fmt.Errorf("open browser tab: %w", err)
		}
	}

	var tabID target.ID
	if c := chromedp.FromContext(tabCtx); c != nil && c.Target != nil {
		tabID = c.Target.TargetID
	}

	load, done := context.WithTimeout(tabCtx, loadTimeout)
	defer done()
	if err := chromedp.Do(load, chromedp.Navigate(targetURL)); err != nil && load.Err() == nil {
		tabCancel()
		return nil, fmt.Errorf("open the page: %w", err)
	}

	return &Page{
		ctx:         tabCtx,
		cancel:      tabCancel,
		formFor:     defaultFormFor,
		browserCtx:  s.browserCtx,
		tabID:       tabID,
		keeperID:    s.keeperID,
		preExisting: preExisting,
	}, nil
}

// Close shuts down the shared Chrome window if it was launched.
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetLocked()
}

// IsDirectATSURL reports whether link points directly to a recognized ATS
// portal (or known embedded-ATS URL pattern) rather than a job aggregator or
// generic careers page.
func IsDirectATSURL(link string) bool {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if _, ok := defaultFormFor(u.Host); ok {
		return true
	}
	return isRecruiteeURL(u) || isTeamtailorApplicationURL(u) || urlHasEmbedHint(u)
}

// CopyToClipboard copies text to the system clipboard.
func CopyToClipboard(ctx context.Context, text string) error {
	name, args, err := clipboardCommand(runtime.GOOS)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func clipboardCommand(goos string) (string, []string, error) {
	switch goos {
	case "darwin":
		return "pbcopy", nil, nil
	case "linux":
		if _, err := exec.LookPath("xclip"); err == nil {
			return "xclip", []string{"-selection", "clipboard"}, nil
		}
		if _, err := exec.LookPath("xsel"); err == nil {
			return "xsel", []string{"--clipboard", "--input"}, nil
		}
		return "", nil, errors.New("clipboard copy requires xclip or xsel on Linux")
	case "windows":
		return "clip", nil, nil
	default:
		return "", nil, fmt.Errorf("clipboard copy is not supported on %s", goos)
	}
}

// RevealFile opens the OS file manager highlighting path.
func RevealFile(ctx context.Context, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(abs); err != nil {
		return err
	}
	name, args, err := revealCommand(runtime.GOOS, abs)
	if err != nil {
		return err
	}
	return exec.CommandContext(ctx, name, args...).Run()
}

func revealCommand(goos, abs string) (string, []string, error) {
	switch goos {
	case "darwin":
		return "open", []string{"-R", abs}, nil
	case "linux":
		return "xdg-open", []string{filepath.Dir(abs)}, nil
	case "windows":
		return "explorer", []string{"/select," + abs}, nil
	default:
		return "", nil, fmt.Errorf("revealing files is not supported on %s", goos)
	}
}
