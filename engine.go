package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/xhwarp/warp-client/internal/connlog"
	"github.com/xhwarp/warp-client/internal/engine"
	"github.com/xhwarp/warp-client/internal/platform"
	"github.com/xhwarp/warp-client/internal/updater"
)

// runEngineDispatch handles `orbit engine <action> [flags]`.
// Every action emits pure JSON on stdout so Windows, macOS, and Linux frontends
// share one canonical Go implementation for platform info, updates, connection
// logs, routing rules, configuration backups, and system proxy management.
func runEngineDispatch(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printEngineUsage(os.Stdout)
		return 0
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	action := args[0]
	rest := args[1:]

	var err error
	switch action {
	case "info":
		err = engineInfoCmd()
	case "update-check":
		err = engineUpdateCheckCmd(ctx, rest)
	case "update-download":
		err = engineUpdateDownloadCmd(ctx, rest)
	case "connlog-tail":
		err = engineConnlogTailCmd(rest)
	case "rules-import":
		err = engineRulesImportCmd(rest)
	case "rules-validate":
		err = engineRulesValidateCmd()
	case "backup-validate":
		err = engineBackupValidateCmd()
	case "backup-export":
		err = engineBackupExportCmd()
	case "backup-import":
		err = engineBackupImportCmd()
	case "settings-get":
		err = engineSettingsGetCmd()
	case "settings-set":
		err = engineSettingsSetCmd()
	case "traffic":
		err = engineTrafficCmd(ctx, rest)
	case "exit-ip":
		err = engineExitIPCmd(ctx, rest)
	case "doctor":
		err = engineDoctorCmd(ctx, rest)
	case "proxy-status":
		err = engineProxyStatusCmd(rest)
	case "proxy-set":
		err = engineProxySetCmd(rest)
	case "proxy-clear":
		err = engineProxyClearCmd()
	case "proxy-plan-set":
		err = engineProxyPlanSetCmd(rest)
	case "proxy-plan-restore":
		err = engineProxyPlanRestoreCmd()
	case "proxy-owner-clear":
		err = engineProxyOwnerClearCmd()
	case "proxy-owner-exists":
		err = engineProxyOwnerExistsCmd()
	case "serve":
		err = engineServeCmd(ctx, rest)
	default:
		err = fmt.Errorf("unknown engine action %q", action)
	}
	if err != nil {
		writeEngineJSON(os.Stderr, map[string]any{"ok": false, "error": err.Error()})
		return 1
	}
	return 0
}

func printEngineUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: orbit engine <action> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Unified cross-platform engine commands (JSON stdout):")
	fmt.Fprintln(w, "  info              Print host OS, arch, directories, and capabilities")
	fmt.Fprintln(w, "  update-check      Check GitHub releases (API + web fallback)")
	fmt.Fprintln(w, "  update-download   Download and SHA-256 verify a release asset")
	fmt.Fprintln(w, "  connlog-tail      Tail and parse mihomo connection logs")
	fmt.Fprintln(w, "  rules-import      Parse Clash/v2rayN rule lines from stdin")
	fmt.Fprintln(w, "  rules-validate    Validate JSON rules array from stdin")
	fmt.Fprintln(w, "  backup-validate   Validate xehn-configuration v1 JSON from stdin")
	fmt.Fprintln(w, "  backup-export     Export current settings.json as xehn-configuration v1 JSON")
	fmt.Fprintln(w, "  backup-import     Validate and import xehn-configuration v1 JSON into settings.json")
	fmt.Fprintln(w, "  settings-get      Read canonical settings.json")
	fmt.Fprintln(w, "  settings-set      Normalize and save settings.json from stdin")
	fmt.Fprintln(w, "  traffic           Query live mihomo traffic totals and category breakdown")
	fmt.Fprintln(w, "  exit-ip           Probe live exit IP, country, and latency via local proxy")
	fmt.Fprintln(w, "  doctor            Run cross-platform diagnostic checks")
	fmt.Fprintln(w, "  proxy-status      Query host system proxy state (Windows/macOS/Linux)")
	fmt.Fprintln(w, "  proxy-set         Set host system proxy to 127.0.0.1:<port>")
	fmt.Fprintln(w, "  proxy-clear       Disable host system proxy")
	fmt.Fprintln(w, "  proxy-plan-set    Validate, save owner record, and output macOS enable commands")
	fmt.Fprintln(w, "  proxy-plan-restore Output ownership-safe macOS restore commands")
	fmt.Fprintln(w, "  proxy-owner-exists Check whether an Orbit macOS proxy ownership record exists")
	fmt.Fprintln(w, "  proxy-owner-clear  Remove the Orbit macOS proxy ownership record after restore")
	fmt.Fprintln(w, "  serve             Run local HTTP+JSON engine API on 127.0.0.1")
}

func writeEngineJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

type engineInfoResponse struct {
	Version  string        `json:"version"`
	Platform platform.Info `json:"platform"`
}

func engineInfoCmd() error {
	return writeEngineJSON(os.Stdout, engineInfoResponse{
		Version:  resolveVersion(),
		Platform: platform.CurrentInfo(),
	})
}

func engineUpdateCheckCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("engine update-check", flag.ContinueOnError)
	current := fs.String("current", resolveVersion(), "current app version")
	goos := fs.String("os", runtime.GOOS, "target OS")
	goarch := fs.String("arch", runtime.GOARCH, "target arch")
	if err := fs.Parse(args); err != nil {
		return err
	}
	res := updater.CheckForUpdates(ctx, *current, *goos, *goarch, "Orbit/"+*current)
	return writeEngineJSON(os.Stdout, res)
}

func engineUpdateDownloadCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("engine update-download", flag.ContinueOnError)
	assetURL := fs.String("url", "", "asset download URL")
	assetName := fs.String("asset", "", "asset file name")
	sha256URL := fs.String("sha256-url", "", "direct GitHub SHA256SUMS.txt URL")
	outPath := fs.String("out", "", "destination file path")
	current := fs.String("current", resolveVersion(), "current app version for User-Agent")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*assetURL) == "" || strings.TrimSpace(*assetName) == "" {
		return fmt.Errorf("-url and -asset are required")
	}
	res, err := updater.DownloadAndVerify(ctx, *assetURL, *assetName, *sha256URL, *outPath, "Orbit/"+*current, nil)
	if err != nil {
		return err
	}
	return writeEngineJSON(os.Stdout, res)
}

func engineConnlogTailCmd(args []string) error {
	fs := flag.NewFlagSet("engine connlog-tail", flag.ContinueOnError)
	filePath := fs.String("file", "", "path to mihomo log file")
	offset := fs.Int64("offset", 0, "byte offset to read from")
	maxEntries := fs.Int("max", 500, "maximum entries to return")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*filePath) == "" {
		return fmt.Errorf("-file is required")
	}
	res, err := connlog.TailFile(*filePath, *offset, *maxEntries)
	if err != nil {
		if os.IsNotExist(err) {
			return writeEngineJSON(os.Stdout, connlog.TailResult{Entries: []connlog.Entry{}, NextOffset: 0})
		}
		return err
	}
	return writeEngineJSON(os.Stdout, res)
}

type engineRulesImportResponse struct {
	Rules   []RuleEntry `json:"rules"`
	Skipped int         `json:"skipped"`
}

func engineRulesImportCmd(args []string) error {
	fs := flag.NewFlagSet("engine rules-import", flag.ContinueOnError)
	defaultAction := fs.String("default-action", ruleActionDirect, "default action for lines without an explicit action")
	if err := fs.Parse(args); err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 2<<20))
	if err != nil {
		return err
	}
	rules, skipped := parseRuleBatch(string(raw), *defaultAction)
	return writeEngineJSON(os.Stdout, engineRulesImportResponse{
		Rules:   rules,
		Skipped: skipped,
	})
}

type engineRuleValidationItem struct {
	Index int    `json:"index"`
	Error string `json:"error,omitempty"`
}

type engineRulesValidateResponse struct {
	Valid  bool                       `json:"valid"`
	Rules  []RuleEntry                `json:"rules"`
	Errors []engineRuleValidationItem `json:"errors,omitempty"`
}

func validateRuleList(in []RuleEntry) engineRulesValidateResponse {
	res := engineRulesValidateResponse{
		Valid: true,
		Rules: make([]RuleEntry, 0, len(in)),
	}
	for i, r := range in {
		norm, err := normalizeRule(r)
		if err != nil {
			res.Valid = false
			res.Errors = append(res.Errors, engineRuleValidationItem{Index: i, Error: err.Error()})
			res.Rules = append(res.Rules, r)
			continue
		}
		res.Rules = append(res.Rules, norm)
	}
	return res
}

func engineRulesValidateCmd() error {
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 2<<20))
	if err != nil {
		return err
	}
	var in []RuleEntry
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("invalid rules JSON: %w", err)
	}
	return writeEngineJSON(os.Stdout, validateRuleList(in))
}

type engineBackupValidateResponse struct {
	Valid  bool          `json:"valid"`
	Error  string        `json:"error,omitempty"`
	Backup *configBackup `json:"backup,omitempty"`
}

func engineBackupValidateCmd() error {
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxBackupBytes+1))
	if err != nil {
		return err
	}
	b, err := decodeConfigBackup(raw)
	if err != nil {
		return writeEngineJSON(os.Stdout, engineBackupValidateResponse{
			Valid: false,
			Error: err.Error(),
		})
	}
	return writeEngineJSON(os.Stdout, engineBackupValidateResponse{
		Valid:  true,
		Backup: &b,
	})
}

func engineBackupExportCmd() error {
	s := loadSettings()
	data, err := encodeConfigBackup(s)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(append(data, '\n'))
	return err
}

func engineBackupImportCmd() error {
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxBackupBytes+1))
	if err != nil {
		return err
	}
	b, err := decodeConfigBackup(raw)
	if err != nil {
		return err
	}
	next := applyConfigBackup(loadSettings(), b)
	if err := saveSettings(next); err != nil {
		return err
	}
	return writeEngineJSON(os.Stdout, map[string]any{
		"ok":       true,
		"settings": next,
		"backup":   b,
	})
}

func engineSettingsGetCmd() error {
	return writeEngineJSON(os.Stdout, loadSettings())
}

func engineSettingsSetCmd() error {
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 2<<20))
	if err != nil {
		return err
	}
	var s clientSettings
	if err := json.Unmarshal(raw, &s); err != nil {
		return fmt.Errorf("invalid settings JSON: %w", err)
	}
	s.normalize()
	if err := saveSettings(s); err != nil {
		return err
	}
	return writeEngineJSON(os.Stdout, s)
}

func engineTrafficCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("engine traffic", flag.ContinueOnError)
	apiAddr := fs.String("api", "127.0.0.1:9090", "mihomo controller address")
	secret := fs.String("secret", "", "mihomo controller secret")
	if err := fs.Parse(args); err != nil {
		return err
	}
	snap, err := engine.QueryTraffic(ctx, *apiAddr, *secret)
	if err != nil {
		return err
	}
	return writeEngineJSON(os.Stdout, snap)
}

func engineExitIPCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("engine exit-ip", flag.ContinueOnError)
	port := fs.Int("port", 7891, "local mixed proxy port")
	if err := fs.Parse(args); err != nil {
		return err
	}
	info, err := engine.CheckExitIP(ctx, *port)
	if err != nil {
		return err
	}
	return writeEngineJSON(os.Stdout, info)
}

func engineDoctorCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("engine doctor", flag.ContinueOnError)
	port := fs.Int("port", 7891, "local mixed proxy port")
	apiAddr := fs.String("api", "", "optional mihomo controller address")
	secret := fs.String("secret", "", "optional mihomo controller secret")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir, _ := appDir()
	checks := engine.RunDoctor(ctx, engine.DoctorOptions{
		AppDir:    dir,
		MixedPort: *port,
		APIAddr:   *apiAddr,
		APISecret: *secret,
	})
	return writeEngineJSON(os.Stdout, map[string]any{"checks": checks})
}

func engineProxyStatusCmd(args []string) error {
	fs := flag.NewFlagSet("engine proxy-status", flag.ContinueOnError)
	port := fs.Int("port", 7891, "local mixed proxy port")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return writeEngineJSON(os.Stdout, platform.QueryProxyState(*port))
}

func engineProxySetCmd(args []string) error {
	fs := flag.NewFlagSet("engine proxy-set", flag.ContinueOnError)
	port := fs.Int("port", 7891, "local mixed proxy port")
	if err := fs.Parse(args); err != nil {
		return err
	}
	snap, err := platform.SetSystemProxy(*port)
	if err != nil {
		return err
	}
	return writeEngineJSON(os.Stdout, map[string]any{
		"ok":       true,
		"snapshot": snap,
	})
}

func engineProxyClearCmd() error {
	if err := platform.ClearSystemProxy(); err != nil {
		return err
	}
	return writeEngineJSON(os.Stdout, map[string]any{"ok": true})
}

func engineProxyPlanSetCmd(args []string) error {
	fs := flag.NewFlagSet("engine proxy-plan-set", flag.ContinueOnError)
	port := fs.Int("port", 7891, "local mixed proxy port")
	if err := fs.Parse(args); err != nil {
		return err
	}
	plan, err := platform.PlanSetSystemProxy(*port)
	if err != nil {
		return err
	}
	return writeEngineJSON(os.Stdout, plan)
}

func engineProxyPlanRestoreCmd() error {
	plan, err := platform.PlanRestoreSystemProxy()
	if err != nil {
		return err
	}
	return writeEngineJSON(os.Stdout, plan)
}

func engineProxyOwnerExistsCmd() error {
	return writeEngineJSON(os.Stdout, map[string]any{
		"exists": platform.HasDarwinProxyOwner(),
	})
}

func engineProxyOwnerClearCmd() error {
	platform.ClearDarwinProxyOwner()
	return writeEngineJSON(os.Stdout, map[string]any{"ok": true})
}

// ---------------------------------------------------------------------------
// Local HTTP+JSON Engine Server (`orbit engine serve`)
// ---------------------------------------------------------------------------

// canonicalCoreLogPath resolves the connection-log request path to the app's
// own core log. The endpoint is reachable by any local process holding the
// bearer token, so an unconstrained path would be an arbitrary-file-read
// primitive; the only legitimate target is <appDir>/core/core.log.
func canonicalCoreLogPath(requested string) (string, error) {
	dir, err := appDir()
	if err != nil {
		return "", fmt.Errorf("resolve app dir: %w", err)
	}
	canonical := filepath.Join(dir, coreDirName, "core.log")
	if strings.TrimSpace(requested) == "" {
		return canonical, nil
	}
	abs, err := filepath.Abs(requested)
	if err != nil {
		return "", fmt.Errorf("invalid log path: %w", err)
	}
	if filepath.Clean(abs) != filepath.Clean(canonical) {
		return "", fmt.Errorf("log path outside the application data directory is not allowed")
	}
	return canonical, nil
}

func newEngineHandler(token string) http.Handler {
	mux := http.NewServeMux()
	var sampler engine.TrafficSampler

	requireAuth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if token != "" {
				got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				if got != token {
					http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
					return
				}
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			next(w, r)
		}
	}

	mux.HandleFunc("/v1/health", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		_ = writeEngineJSON(w, engineInfoResponse{
			Version:  resolveVersion(),
			Platform: platform.CurrentInfo(),
		})
	}))

	mux.HandleFunc("/v1/update/check", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		cur := r.URL.Query().Get("current")
		if cur == "" {
			cur = resolveVersion()
		}
		goos := r.URL.Query().Get("os")
		goarch := r.URL.Query().Get("arch")
		res := updater.CheckForUpdates(r.Context(), cur, goos, goarch, "Orbit/"+cur)
		_ = writeEngineJSON(w, res)
	}))

	mux.HandleFunc("/v1/connlog", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		filePath, err := canonicalCoreLogPath(r.URL.Query().Get("file"))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
			return
		}
		offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		maxEntries, _ := strconv.Atoi(r.URL.Query().Get("max"))
		if maxEntries <= 0 {
			maxEntries = 500
		}
		res, err := connlog.TailFile(filePath, offset, maxEntries)
		if err != nil {
			if os.IsNotExist(err) {
				_ = writeEngineJSON(w, connlog.TailResult{Entries: []connlog.Entry{}, NextOffset: 0})
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
			return
		}
		_ = writeEngineJSON(w, res)
	}))

	mux.HandleFunc("/v1/rules/import", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Text          string `json:"text"`
			DefaultAction string `json:"default_action"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
			return
		}
		rules, skipped := parseRuleBatch(req.Text, req.DefaultAction)
		_ = writeEngineJSON(w, engineRulesImportResponse{Rules: rules, Skipped: skipped})
	}))

	mux.HandleFunc("/v1/rules/validate", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in []RuleEntry
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
			return
		}
		_ = writeEngineJSON(w, validateRuleList(in))
	}))

	mux.HandleFunc("/v1/backup/validate", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBackupBytes+1))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
			return
		}
		b, err := decodeConfigBackup(raw)
		if err != nil {
			_ = writeEngineJSON(w, engineBackupValidateResponse{Valid: false, Error: err.Error()})
			return
		}
		_ = writeEngineJSON(w, engineBackupValidateResponse{Valid: true, Backup: &b})
	}))

	mux.HandleFunc("/v1/proxy/status", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		port, _ := strconv.Atoi(r.URL.Query().Get("port"))
		if port <= 0 {
			port = 7891
		}
		_ = writeEngineJSON(w, platform.QueryProxyState(port))
	}))

	mux.HandleFunc("/v1/settings", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = writeEngineJSON(w, loadSettings())
		case http.MethodPut, http.MethodPost:
			var s clientSettings
			if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&s); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
				return
			}
			s.normalize()
			if err := saveSettings(s); err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
				return
			}
			_ = writeEngineJSON(w, s)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))

	mux.HandleFunc("/v1/backup/export", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		data, err := encodeConfigBackup(loadSettings())
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
			return
		}
		_, _ = w.Write(data)
	}))

	mux.HandleFunc("/v1/backup/import", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBackupBytes+1))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
			return
		}
		b, err := decodeConfigBackup(raw)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
			return
		}
		next := applyConfigBackup(loadSettings(), b)
		if err := saveSettings(next); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
			return
		}
		_ = writeEngineJSON(w, map[string]any{"ok": true, "settings": next, "backup": b})
	}))

	mux.HandleFunc("/v1/traffic", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		apiAddr := r.URL.Query().Get("api")
		if apiAddr == "" {
			apiAddr = "127.0.0.1:9090"
		}
		secret := r.URL.Query().Get("secret")
		snap, err := engine.QueryTraffic(r.Context(), apiAddr, secret)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
			return
		}
		_ = writeEngineJSON(w, sampler.Observe(time.Now(), snap))
	}))

	mux.HandleFunc("/v1/exit-ip", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		port, _ := strconv.Atoi(r.URL.Query().Get("port"))
		if port <= 0 {
			port = 7891
		}
		info, err := engine.CheckExitIP(r.Context(), port)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			_ = writeEngineJSON(w, map[string]string{"error": err.Error()})
			return
		}
		_ = writeEngineJSON(w, info)
	}))

	mux.HandleFunc("/v1/doctor", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		port, _ := strconv.Atoi(r.URL.Query().Get("port"))
		if port <= 0 {
			port = 7891
		}
		dir, _ := appDir()
		checks := engine.RunDoctor(r.Context(), engine.DoctorOptions{
			AppDir:    dir,
			MixedPort: port,
			APIAddr:   r.URL.Query().Get("api"),
			APISecret: r.URL.Query().Get("secret"),
		})
		_ = writeEngineJSON(w, map[string]any{"checks": checks})
	}))

	return mux
}

func engineServeCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("engine serve", flag.ContinueOnError)
	listenAddr := fs.String("listen", "127.0.0.1:0", "localhost listen address")
	token := fs.String("token", "", "bearer token (auto-generated if empty)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// The API exposes settings (subscription URLs carry access tokens) and
	// engine capabilities, so it may only listen on the loopback interface.
	// A user who wants LAN reachability should front it with their own
	// authenticated reverse proxy instead of widening this server.
	if host, _, err := net.SplitHostPort(*listenAddr); err != nil {
		return fmt.Errorf("invalid -listen address: %w", err)
	} else if h := strings.TrimSpace(host); h != "" && h != "127.0.0.1" && h != "localhost" && h != "::1" {
		return fmt.Errorf("refusing to listen on %q: the engine API only serves loopback addresses", *listenAddr)
	}
	tok := *token
	if tok == "" {
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err != nil {
			return err
		}
		tok = hex.EncodeToString(buf)
	}
	ln, err := net.Listen("tcp", *listenAddr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           newEngineHandler(tok),
		ReadHeaderTimeout: 10 * time.Second,
	}
	_ = writeEngineJSON(os.Stdout, map[string]string{
		"addr":  ln.Addr().String(),
		"token": tok,
	})
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}
