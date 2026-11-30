//go:build ignore

// Screenshot logs in to the local web UI as the viewer and saves a full-page
// PNG of each given page, for the demonstration evidence (scripts/demo).
// It uses the locally installed Chrome through chromedp (already a project
// dependency) with no network beyond loopback, like TestWebUIEndToEnd.
// The viewer account is read from ENV_FILE, never from the command line.
//
//	go run ./scripts/demo/screenshot.go -base http://127.0.0.1:18081 -env FILE -out DIR name=/path ...
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
)

func main() {
	base := flag.String("base", "http://127.0.0.1:18081", "web UI base URL (loopback only)")
	envFile := flag.String("env", "", "env file with API_VIEWER_USER and API_VIEWER_PASSWORD")
	out := flag.String("out", ".", "directory for the PNG files")
	flag.Parse()
	if err := run(*base, *envFile, *out, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "screenshot:", err)
		os.Exit(1)
	}
}

func readEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	env := map[string]string{}
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if k, v, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") {
			env[k] = v
		}
	}
	return env, s.Err()
}

func chrome() (string, error) {
	candidates := []string{"google-chrome", "chromium"}
	if runtime.GOOS == "darwin" {
		candidates = append([]string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"}, candidates...)
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", errors.New("no local Chrome found")
}

func run(base, envFile, out string, pages []string) error {
	if !strings.HasPrefix(base, "http://127.0.0.1:") && !strings.HasPrefix(base, "http://localhost:") {
		return fmt.Errorf("base %q must be a loopback URL", base)
	}
	env, err := readEnv(envFile)
	if err != nil {
		return err
	}
	user, password := env["API_VIEWER_USER"], env["API_VIEWER_PASSWORD"]
	if user == "" || password == "" {
		return errors.New("viewer account missing from the env file")
	}
	path, err := chrome()
	if err != nil {
		return err
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(path),
		chromedp.WindowSize(1360, 900),
		chromedp.ProxyServer("http://no-network.invalid:9"),
		chromedp.Flag("proxy-bypass-list", "127.0.0.1;localhost;[::1]"),
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	defer cancelCtx()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	if err := chromedp.Do(ctx,
		chromedp.Navigate(base+"/login"),
		chromedp.WaitVisible(chromedp.CSS("#username")),
		chromedp.SendKeys(chromedp.CSS("#username"), user),
		chromedp.SendKeys(chromedp.CSS("#password"), password),
		chromedp.Click(chromedp.CSS(`form[action="/login"] button`)),
		chromedp.WaitVisible(chromedp.CSS(".user-box .role")),
	); err != nil {
		return fmt.Errorf("logging in: %w", err)
	}
	for _, p := range pages {
		name, page, ok := strings.Cut(p, "=")
		if !ok || !strings.HasPrefix(page, "/") {
			return fmt.Errorf("page %q must be name=/path", p)
		}
		if err := chromedp.Do(ctx, chromedp.Navigate(base+page), chromedp.WaitVisible(chromedp.CSS("main"))); err != nil {
			return fmt.Errorf("opening %s: %w", page, err)
		}
		time.Sleep(500 * time.Millisecond)
		png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90))
		if err != nil {
			return err
		}
		file := filepath.Join(out, name+".png")
		if err := os.WriteFile(file, png, 0o644); err != nil {
			return err
		}
		fmt.Println(file)
	}
	return nil
}
