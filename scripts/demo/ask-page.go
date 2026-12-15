//go:build ignore

// Ask-page logs in to the local web UI as the viewer, submits each question
// once through the Ask page and saves a full-page PNG of the finished result,
// printing the job ID of each (rehearsal evidence, M4). The viewer account is
// read from ENV_FILE, never from the command line; loopback only.
//
//	go run ./scripts/demo/ask-page.go -base http://127.0.0.1:8091 -env FILE -out DIR 'name|mode|question' ...
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
)

func main() {
	base := flag.String("base", "http://127.0.0.1:8091", "web UI base URL (loopback only)")
	envFile := flag.String("env", "", "env file with API_VIEWER_USER and API_VIEWER_PASSWORD")
	out := flag.String("out", ".", "directory for the PNG files")
	flag.Parse()
	if err := run(*base, *envFile, *out, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "ask-page:", err)
		os.Exit(1)
	}
}

func readEnv(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && !strings.HasPrefix(k, "#") {
			env[k] = v
		}
	}
	return env, nil
}

func run(base, envFile, out string, questions []string) error {
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		return fmt.Errorf("base %q must be a loopback URL", base)
	}
	env, err := readEnv(envFile)
	if err != nil {
		return err
	}
	user, password := env["API_VIEWER_USER"], env["API_VIEWER_PASSWORD"]
	if user == "" || password == "" {
		return fmt.Errorf("viewer account missing from the env file")
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"),
		chromedp.WindowSize(1360, 900),
		chromedp.ProxyServer("http://no-network.invalid:9"),
		chromedp.Flag("proxy-bypass-list", "127.0.0.1"),
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	defer cancelCtx()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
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
	// Each question is submitted exactly once; a failure stops the program.
	for _, q := range questions {
		parts := strings.SplitN(q, "|", 3)
		if len(parts) != 3 {
			return fmt.Errorf("%q must be name|mode|question", q)
		}
		name, mode, text := parts[0], parts[1], parts[2]
		if err := chromedp.Do(ctx,
			chromedp.Navigate(base+"/ask"),
			chromedp.WaitVisible(chromedp.CSS("#question")),
			chromedp.SetValue(chromedp.CSS("#question"), text),
			chromedp.SetValue(chromedp.CSS("#mode"), mode),
			chromedp.SetValue(chromedp.CSS("#config"), "B"),
			chromedp.Click(chromedp.CSS(".ask-form button[type=submit]")),
			chromedp.WaitVisible(chromedp.CSS(".ask-job")),
		); err != nil {
			return fmt.Errorf("submitting %s: %w", name, err)
		}
		var url string
		if url, err = chromedp.Run(ctx, chromedp.Location()); err != nil {
			return err
		}
		fmt.Println(name, url)
		// Reload until the page shows a finished result (answer, refusal or error).
		for i := 0; ; i++ {
			var done bool
			if done, err = chromedp.Run(ctx, chromedp.Evaluate[bool](`!document.querySelector('.ask-progress') && !!document.querySelector('.ask-job')`)); err != nil {
				return err
			}
			if done {
				break
			}
			if i > 60 {
				return fmt.Errorf("%s: not finished", name)
			}
			time.Sleep(3 * time.Second)
			if err := chromedp.Do(ctx, chromedp.Navigate(url), chromedp.WaitVisible(chromedp.CSS(".ask-job"))); err != nil {
				return err
			}
		}
		png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(out, name+".png"), png, 0o600); err != nil {
			return err
		}
	}
	return nil
}
