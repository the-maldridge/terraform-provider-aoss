// Command collect records a session with a live AOS-S switch as a test
// fixture: a bowden transcript of every byte in both directions, plus the
// output of each command as plain files for the parser tests.
//
// It runs client.Collect, the sequence TestFixtureReplay replays, so a
// new recording replays without any test changes.
//
// It uses the same environment variables as the provider:
//
//	AOSS_HOST, AOSS_USERNAME, AOSS_PASSWORD
//
// and writes to AOSS_OUT, which must be set: write outside the
// repository, review the capture, then copy it into fixtures/.
//
// Optional:
//
//	AOSS_PORT         SSH port (default 22)
//	AOSS_TRANSPORT    "ssh" (default, the built-in client) or "exec" (the
//	                  system ssh binary, with your ~/.ssh/config)
//	AOSS_KNOWN_HOSTS  known_hosts file (default ~/.ssh/known_hosts)
//	AOSS_INTERFACE    interface to visit (default 1)
//	AOSS_VLAN         VLAN to visit (default 1)
//
// The switch is left as it was found: the collection only enters and
// leaves existing objects, and saves the running config at the end. See
// cmd/collect/README.md for the expected starting configuration.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/the-maldridge/bowden/transcript"
	bexec "github.com/the-maldridge/bowden/transport/exec"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

// timeout bounds the whole collection.
const timeout = 5 * time.Minute

func main() {
	// With the exec transport, ssh runs this binary again to ask for the
	// password; this answers it and exits.
	bexec.AskpassMain()

	cfg := client.Config{
		Host:       os.Getenv("AOSS_HOST"),
		Username:   os.Getenv("AOSS_USERNAME"),
		Password:   os.Getenv("AOSS_PASSWORD"),
		Transport:  envOr("AOSS_TRANSPORT", client.TransportSSH),
		KnownHosts: os.Getenv("AOSS_KNOWN_HOSTS"),
	}
	out := os.Getenv("AOSS_OUT")
	for name, v := range map[string]string{"AOSS_HOST": cfg.Host, "AOSS_USERNAME": cfg.Username, "AOSS_PASSWORD": cfg.Password, "AOSS_OUT": out} {
		if v == "" {
			fatal("missing environment", fmt.Errorf("%s must be set", name))
		}
	}
	if p := os.Getenv("AOSS_PORT"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			fatal("AOSS_PORT", err)
		}
		cfg.Port = n
	}
	opts := client.CollectOptions{Interface: envOr("AOSS_INTERFACE", "1"), VLAN: envOr("AOSS_VLAN", "1")}
	if err := os.MkdirAll(filepath.Join(out, "shows"), 0o755); err != nil {
		fatal("creating output directory", err)
	}

	// The transcript is written as the session runs, so a failed run
	// still shows exactly what the switch sent last.
	recPath := filepath.Join(out, "session.transcript")
	rec, err := os.Create(recPath)
	if err != nil {
		fatal("creating transcript", err)
	}
	defer rec.Close()
	cfg.Record = rec
	cfg.RecordHeader = []transcript.Field{
		{Key: "platform", Value: "hp_aoss"},
		{Key: "device", Value: cfg.Host},
		{Key: "transport", Value: cfg.Transport},
		{Key: "source", Value: "cmd/collect"},
		{Key: "recorded", Value: time.Now().UTC().Format(time.RFC3339)},
	}

	cl, err := client.New(cfg)
	if err != nil {
		fatal("configuring", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := cl.Open(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "hint: %s ends where the login stopped\n", recPath)
		fatal("opening session to "+cfg.Host, err)
	}
	got := client.Collect(ctx, cl, opts)
	if err := cl.Close(ctx); err != nil {
		got.Errors = append(got.Errors, err)
	}

	files := make([]string, 0, len(got.Files))
	for name, content := range got.Files {
		if err := os.WriteFile(filepath.Join(out, name), []byte(content), 0o644); err != nil {
			fatal("writing "+name, err)
		}
		files = append(files, name)
	}
	sort.Strings(files)

	var b strings.Builder
	b.WriteString("collector run summary\n=====================\n")
	if len(got.Errors) == 0 {
		b.WriteString("status: ok\n")
	} else {
		b.WriteString("status: FAILED\n")
		for _, err := range got.Errors {
			fmt.Fprintf(&b, "  %v\n", err)
		}
	}
	b.WriteString("\nfiles captured:\n  session.transcript\n")
	for _, f := range files {
		b.WriteString("  " + f + "\n")
	}
	if err := os.WriteFile(filepath.Join(out, "summary.txt"), []byte(b.String()), 0o644); err != nil {
		fatal("writing summary", err)
	}
	if len(got.Errors) > 0 {
		for _, err := range got.Errors {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
		fmt.Fprintf(os.Stderr, "the recording is in %s; sections are marked with N events\n", recPath)
		os.Exit(1)
	}
	fmt.Printf("fixtures written to %s\n", out)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func fatal(step string, err error) {
	fmt.Fprintf(os.Stderr, "fatal: %s: %v\n", step, err)
	os.Exit(1)
}
