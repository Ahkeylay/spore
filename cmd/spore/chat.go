package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/pflag"

	"spore/internal/config"
	"spore/internal/gguf"
	"spore/internal/hw"
	"spore/internal/runner"
	"spore/internal/swarm"
	"spore/internal/ui"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type turnRecord struct {
	Index         int
	Thinking      string
	ThinkDuration time.Duration
	ThinkTokens   int
	Answer        string
	OutTokens     int
	PromptTokens  int
	TokensPerSec  float64
	TotalDuration time.Duration
}

type runningServer struct {
	cmd     *exec.Cmd
	cancel  context.CancelFunc
	exitCh  chan error
	out     *syncBuffer
	apiBase string
	device  string
	isGPU   bool
}

func (rs *runningServer) stop() {
	if rs == nil {
		return
	}
	rs.cancel()
	select {
	case <-rs.exitCh:
	case <-time.After(3 * time.Second):
	}
}

func cmdChat(args []string) error {
	return runChatWithPreset(nil, "", args)
}

func runChatWithPreset(overridePreset *config.ModelPreset, displayName string, args []string) error {
	enableANSI()

	var ownArgs, runnerArgs []string
	for i, a := range args {
		if a == "--" {
			ownArgs = args[:i]
			runnerArgs = args[i+1:]
			break
		}
	}
	if ownArgs == nil && runnerArgs == nil {
		ownArgs = args
	}

	globalCfg := config.LoadGlobal()

	fs := pflag.NewFlagSet("chat", pflag.ExitOnError)
	quant := fs.String("quant", "", "quant filter (e.g. Q4_K_M or 'auto')")
	saveDir := fs.String("save-dir", defaultCacheDir(), "model download cache directory")
	indexURL := fs.String("index", defaultIndexSpec(), "comma-separated static manifest index mirrors or local dirs")
	openFace := fs.String("openface", "https://openface.co", "OpenFace catalog fallback URL/file")
	hfFallback := fs.Bool("hf-fallback", true, "fall back to direct Hugging Face download if not in index/OpenFace")
	hfToken := fs.String("hf-token", os.Getenv("HF_TOKEN"), "optional Hugging Face bearer token")
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	swarmName := fs.String("swarm", "", "optional private team swarm profile")
	mmproj := fs.Bool("mmproj", false, "also download and pass --mmproj vision file")
	allowKeyChange := fs.Bool("allow-key-change", false, "update TOFU keyring for org")
	noSeed := fs.Bool("no-seed", !globalCfg.AutoSeed, "disable background seeding during chat")
	lanOnly := fs.Bool("lan-only", false, "LAN/air-gapped mode")
	maxUp := fs.Int("max-upload", globalCfg.UploadCapKBps(), "background seeding upload cap in KB/s")
	maxUpMB := fs.Float64("max-upload-mbps", -1, "background seeding upload cap in MB/s (0 = unlimited; overrides --max-upload)")
	btPort := fs.Int("port", 6881, "BitTorrent listen port")
	apiPort := fs.Int("api-port", 0, "local llama-server HTTP port (0 = auto free port)")
	bin := fs.String("bin", "", "inference server binary (defaults to auto-detected llama-server)")
	systemPrompt := fs.String("system", "", "override system prompt")
	thinkFlag := fs.String("think", "", "thinking display mode: collapse, show, or off")
	tuneBefore := fs.Bool("tune", false, "open interactive tuning menu before launching")
	skipSHA := fs.Bool("skip-sha256", false, "skip extra post-download SHA-256 pass")
	var peers []string
	fs.StringArrayVar(&peers, "peer", nil, "direct peer address host:port (repeatable)")
	fs.Parse(ownArgs)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore chat [flags] <local.gguf | target[:auto]> [-- <llama-server args...>]")
	}

	uploadCapKBps := *maxUp
	if fs.Changed("max-upload-mbps") && *maxUpMB >= 0 {
		if *maxUpMB == 0 {
			uploadCapKBps = 0
		} else {
			uploadCapKBps = int(math.Round(*maxUpMB * 1024.0))
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Ensure llama-server binary is ready (auto-offer `spore setup` if missing).
	serverBin, err := ensureRunnerBinary(ctx, *bin)
	if err != nil {
		return err
	}

	rawArg := strings.Trim(strings.TrimSpace(fs.Args()[0]), `"'`)
	var modelPath, mmprojPath string
	var cleanupFn func()

	// Direct local .gguf (or Ollama blob) path? Launch straight away without resolving!
	if st, statErr := os.Stat(rawArg); statErr == nil && !st.IsDir() &&
		!strings.HasSuffix(strings.ToLower(rawArg), ".json") &&
		!strings.HasSuffix(strings.ToLower(rawArg), ".torrent") {
		modelPath = rawArg
		if sib := findSiblingMMProj(modelPath); sib != "" {
			mmprojPath = sib
		}
	} else {
		rawTarget, inlineQuant := gguf.ParseTarget(rawArg)
		q := *quant
		if q == "" {
			q = inlineQuant
		}
		if q == "" {
			q = "auto"
		}
		prepared, err := prepareModelForExecution(ctx, execPullOpts{
			RawTarget:      rawTarget,
			Quant:          q,
			SaveDir:        *saveDir,
			IndexURL:       *indexURL,
			OpenFaceAPI:    *openFace,
			HFFallback:     *hfFallback,
			HFToken:        *hfToken,
			TrustedPubKey:  *trusted,
			SwarmName:      *swarmName,
			WantMMProj:     *mmproj,
			AllowKeyChange: *allowKeyChange,
			NoSeed:         *noSeed,
			LANOnly:        *lanOnly,
			MaxUploadKBps:  uploadCapKBps,
			ListenPort:     *btPort,
			PortExplicit:   fs.Changed("port"),
			SkipSHA:        *skipSHA,
			Peers:          peers,
		})
		if err != nil {
			return err
		}
		modelPath = prepared.ModelPath
		mmprojPath = prepared.MMProjPath
		cleanupFn = prepared.Cleanup
	}
	if cleanupFn != nil {
		defer cleanupFn()
	}

	var modelSize int64
	if st, err := os.Stat(modelPath); err == nil {
		modelSize = st.Size()
	}
	modelLabel := strings.TrimSpace(displayName)
	if modelLabel == "" {
		modelLabel = filepath.Base(modelPath)
	}
	presetKey := modelPath
	if displayName != "" {
		presetKey = displayName
	}

	prof := hw.Detect()
	preset, isSaved := config.ResolvePreset(prof, presetKey, modelSize, globalCfg)
	if overridePreset != nil {
		preset = *overridePreset
	}

	if *systemPrompt != "" {
		preset.SystemPrompt = *systemPrompt
	}
	if *thinkFlag != "" {
		v := strings.ToLower(strings.TrimSpace(*thinkFlag))
		if v == "collapse" || v == "show" || v == "off" {
			preset.ThinkingMode = v
		}
	}

	if *tuneBefore && isInteractiveTerminal() {
		updated, savedNow, terr := runModelTuner(stdinReader, prof, presetKey, modelLabel, modelSize, globalCfg, preset)
		if terr != nil {
			return terr
		}
		preset = updated
		if savedNow {
			isSaved = true
		}
	}

	// Keep the llama-server process tied to a dedicated server context so a
	// single Ctrl+C during generation cancels only the current reply instead of
	// killing the server and dropping the user out of chat.
	srvParentCtx, cancelSrvParent := context.WithCancel(context.Background())
	defer cancelSrvParent()

	srv, err := launchChatServer(srvParentCtx, serverBin, modelPath, mmprojPath, modelLabel, *apiPort, preset, runnerArgs)
	if err != nil {
		return err
	}
	defer func() {
		if srv != nil {
			srv.stop()
		}
	}()

	// Stop the broad startup signal listener now that the server is healthy;
	// we handle Ctrl+C per-turn during streaming and let /quit exit cleanly.
	stop()

	printChatHeader(modelLabel, mmprojPath, preset, isSaved, srv, prof)

	history := []chatMessage{{Role: "system", Content: preset.SystemPrompt}}
	var turns []turnRecord
	reader := stdinReader

	for {
		fmt.Printf("%syou %s>%s ", ansiBold+colGlow, colDim, ansiReset)
		line, err := reader.ReadString('\n')
		if err != nil {
			fmt.Println()
			return nil
		}
		input := strings.TrimSpace(line)
		if input == "" {
			continue
		}

		// Slash commands (lean pi-style controls).
		if strings.HasPrefix(input, "/") {
			handled, quit, newSrv, newPreset := handleChatSlashCommand(
				srvParentCtx, input, reader, prof, presetKey, modelPath, mmprojPath, modelLabel, modelSize, serverBin, *apiPort, runnerArgs,
				globalCfg, srv, preset, &history, &turns,
			)
			if newSrv != nil {
				srv = newSrv
			}
			preset = newPreset
			if quit {
				return nil
			}
			if handled {
				continue
			}
		}
		if input == "exit" {
			return nil
		}

		history = append(history, chatMessage{Role: "user", Content: input})
		turnCtx, cancelTurn := signal.NotifyContext(srvParentCtx, os.Interrupt, syscall.SIGTERM)
		rec, err := streamChatTurn(turnCtx, srv, preset, history, len(turns)+1)
		cancelTurn()
		fmt.Println()
		if err != nil {
			if turnCtx.Err() != nil {
				fmt.Printf("  %s[interrupted]%s\n\n", colAmber, ansiReset)
				if strings.TrimSpace(rec.Answer) != "" {
					turns = append(turns, rec)
					history = append(history, chatMessage{Role: "assistant", Content: rec.Answer})
				} else {
					history = history[:len(history)-1]
				}
				continue
			}
			fmt.Printf("  %serror: %v%s\n\n", colCoral, err, ansiReset)
			history = history[:len(history)-1]
			continue
		}
		turns = append(turns, rec)
		history = append(history, chatMessage{Role: "assistant", Content: rec.Answer})
	}
}

func launchChatServer(ctx context.Context, serverBin, modelPath, mmprojPath, modelLabel string, requestedPort int, preset config.ModelPreset, runnerArgs []string) (*runningServer, error) {
	httpPort := requestedPort
	if httpPort <= 0 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("allocate local API port: %w", err)
		}
		httpPort = ln.Addr().(*net.TCPAddr).Port
		ln.Close()
	}

	buildArgs := func(compatFallback bool) []string {
		args := []string{"-m", modelPath, "--host", "127.0.0.1", "--port", strconv.Itoa(httpPort)}
		if mmprojPath != "" {
			args = append(args, "--mmproj", mmprojPath)
		}
		if len(runnerArgs) > 0 {
			args = append(args, runnerArgs...)
			return args
		}
		if compatFallback {
			// Minimal universal flags if an older llama-server rejected --flash-attn/--jinja/--reasoning-budget.
			if preset.ContextSize > 0 {
				args = append(args, "-c", strconv.Itoa(preset.ContextSize))
			}
			if preset.GPULayers >= 0 {
				args = append(args, "-ngl", strconv.Itoa(preset.GPULayers))
			}
			if preset.Threads > 0 {
				args = append(args, "-t", strconv.Itoa(preset.Threads))
			}
			return args
		}
		args = append(args, preset.ServerArgs()...)
		return args
	}

	tryStart := func(srvArgs []string) (*runningServer, error) {
		srvCtx, stopSrv := context.WithCancel(ctx)
		cmd := runner.PrepareCommand(srvCtx, serverBin, srvArgs...)
		baseEnv := cmd.Env
		if baseEnv == nil {
			baseEnv = os.Environ()
		}
		cmd.Env = stripEnvVar(baseEnv, "LLAMA_API_KEY")

		srvOut := &syncBuffer{}
		cmd.Stdout = srvOut
		cmd.Stderr = srvOut
		if err := cmd.Start(); err != nil {
			stopSrv()
			return nil, fmt.Errorf("start %s: %w", serverBin, err)
		}
		exitCh := make(chan error, 1)
		go func() {
			exitCh <- cmd.Wait()
		}()

		apiBase := fmt.Sprintf("http://127.0.0.1:%d", httpPort)
		if err := waitForServerHealth(srvCtx, apiBase, modelLabel, serverBin, exitCh); err != nil {
			stopSrv()
			select {
			case <-exitCh:
			case <-time.After(2 * time.Second):
			}
			tail := strings.TrimSpace(srvOut.String())
			if len(tail) > 900 {
				tail = tail[len(tail)-900:]
			}
			if tail != "" {
				return nil, fmt.Errorf("llama-server failed to start (%s): %w\n--- runner output ---\n%s",
					serverBin, err, tail)
			}
			return nil, fmt.Errorf("llama-server failed to start (%s): %w", serverBin, err)
		}

		device, isGPU := runner.DetectComputeDevice(srvOut.String())
		return &runningServer{
			cmd:     cmd,
			cancel:  stopSrv,
			exitCh:  exitCh,
			out:     srvOut,
			apiBase: apiBase,
			device:  device,
			isGPU:   isGPU,
		}, nil
	}

	rs, err := tryStart(buildArgs(false))
	if err != nil && len(runnerArgs) == 0 {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "invalid argument") ||
			strings.Contains(low, "unknown argument") ||
			strings.Contains(low, "unrecognized") ||
			strings.Contains(low, "flash_attn") ||
			strings.Contains(low, "flash-attn") ||
			strings.Contains(low, "cache-type") {
			fmt.Fprintf(os.Stderr, "  %sRetrying with universal compatibility flags...%s\n", colAmber, ansiReset)
			rs, err = tryStart(buildArgs(true))
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w\n\nTip: run `spore setup --force` to install the latest official GPU-accelerated llama.cpp", err)
	}
	return rs, nil
}

func printChatHeader(modelName, mmprojPath string, preset config.ModelPreset, isSaved bool, srv *runningServer, prof hw.Profile) {
	modeBadge := "Auto"
	if isSaved && !preset.AutoTune {
		modeBadge = "Tuned"
	}
	title := fitWidth(modelName, 40)
	devLine := fitWidth(fmt.Sprintf("Device   : %s · ctx %d · fa %s · %dt", srv.device, preset.ContextSize, preset.FlashAttn, preset.Threads), 62)
	apiLine := fitWidth(fmt.Sprintf("Endpoint : %s/v1 · think: %s", srv.apiBase, preset.ThinkingMode), 62)
	cmdLine := fitWidth("Commands : /think  /tune  /params  /retry  /clear  /quit", 62)

	fmt.Printf("\n  %s╭──────────────────────────────────────────────────────────────────╮%s\n", colMint, ansiReset)
	fmt.Printf("  %s│%s  %s* SPORE CHAT%s  %s%s%s  %s[%s]%s  %s│%s\n",
		colMint, ansiReset, ansiBold+colGlow, ansiReset, colCream, title, ansiReset, colLavender, fitWidth(modeBadge, 5), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colMuted, devLine, ansiReset, colMint, ansiReset)
	if mmprojPath != "" {
		visLine := fitWidth("Vision   : "+filepath.Base(mmprojPath)+" (auto-paired)", 62)
		fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colLavender, visLine, ansiReset, colMint, ansiReset)
	}
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colMuted, apiLine, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colMuted, cmdLine, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s╰──────────────────────────────────────────────────────────────────╯%s\n", colMint, ansiReset)

	// Warn clearly if the user has a GPU but llama-server still loaded on CPU!
	vendor := prof.PrimaryVendor()
	if !srv.isGPU && vendor != "" && vendor != "CPU" && preset.GPULayers > 0 {
		fmt.Printf("\n  %s! Running on CPU even though %s GPU was detected.%s\n", colAmber, vendor, ansiReset)
		fmt.Printf("  %s  Run `spore setup --force` (or TUI [8] -> [1]) to install the native %s GPU build.%s\n", colMuted, vendor, ansiReset)
	}
	fmt.Println()
}

func handleChatSlashCommand(
	ctx context.Context,
	input string,
	reader *bufio.Reader,
	prof hw.Profile,
	presetKey, modelPath, mmprojPath, modelLabel string,
	modelSize int64,
	serverBin string,
	apiPort int,
	runnerArgs []string,
	globalCfg config.GlobalConfig,
	srv *runningServer,
	preset config.ModelPreset,
	history *[]chatMessage,
	turns *[]turnRecord,
) (handled bool, quit bool, newSrv *runningServer, newPreset config.ModelPreset) {
	newPreset = preset
	fields := strings.Fields(input)
	cmd := strings.ToLower(fields[0])

	switch cmd {
	case "/quit", "/exit", "/q":
		return true, true, nil, preset

	case "/clear":
		*history = (*history)[:1]
		*turns = nil
		fmt.Printf("  %sConversation cleared.%s\n\n", colMuted, ansiReset)
		return true, false, nil, preset

	case "/help", "/?":
		fmt.Printf("\n  %sChat Commands:%s\n", ansiBold+colGlow, ansiReset)
		fmt.Printf("    %s/think%s  %s(or /t)%s        Expand last thinking trace (or `/think 2` for turn #2)\n", colMint, ansiReset, colMuted, ansiReset)
		fmt.Printf("    %s/think show|collapse|off%s  Change thinking display mode live\n", colMint, ansiReset)
		fmt.Printf("    %s/tune%s                  Tune & save model settings (hot-restarts if needed)\n", colMint, ansiReset)
		fmt.Printf("    %s/params%s                Show active device, context, GPU layers & sampling\n", colMint, ansiReset)
		fmt.Printf("    %s/retry%s                 Regenerate the last assistant response\n", colMint, ansiReset)
		fmt.Printf("    %s/system <text>%s         Update the system prompt\n", colMint, ansiReset)
		fmt.Printf("    %s/clear%s                 Clear conversation history\n", colMint, ansiReset)
		fmt.Printf("    %s/quit%s                  Exit chat\n\n", colMint, ansiReset)
		return true, false, nil, preset

	case "/think", "/t":
		if len(fields) >= 2 {
			arg := strings.ToLower(fields[1])
			if arg == "show" || arg == "collapse" || arg == "off" {
				newPreset.ThinkingMode = arg
				fmt.Printf("  %s*%s  Thinking display set to %s%s%s\n\n", colMint, ansiReset, colCream, arg, ansiReset)
				return true, false, nil, newPreset
			}
			if idx, err := strconv.Atoi(arg); err == nil && idx >= 1 && idx <= len(*turns) {
				printExpandedThinking((*turns)[idx-1])
				return true, false, nil, preset
			}
		}
		if len(*turns) == 0 {
			fmt.Printf("  %sNo turns yet.%s\n\n", colMuted, ansiReset)
			return true, false, nil, preset
		}
		// Find the most recent turn that actually had thinking content.
		for i := len(*turns) - 1; i >= 0; i-- {
			if strings.TrimSpace((*turns)[i].Thinking) != "" {
				printExpandedThinking((*turns)[i])
				return true, false, nil, preset
			}
		}
		fmt.Printf("  %sNo thinking trace was emitted by this model yet.%s\n\n", colMuted, ansiReset)
		return true, false, nil, preset

	case "/params", "/status":
		fmt.Printf("\n  %sActive Session:%s\n", ansiBold+colGlow, ansiReset)
		fmt.Printf("    Model    : %s%s%s\n", colCream, modelLabel, ansiReset)
		fmt.Printf("    Device   : %s%s%s\n", colCream, srv.device, ansiReset)
		fmt.Printf("    Config   : %s%s%s\n", colMuted, preset.SummaryLine(), ansiReset)
		fmt.Printf("    Sampling : %stemp=%.2g  top_p=%.2g  top_k=%d  repeat_penalty=%.2g%s\n",
			colMuted, preset.Temperature, preset.TopP, preset.TopK, preset.RepeatPenalty, ansiReset)
		fmt.Printf("    Endpoint : %s%s/v1%s\n\n", colMuted, srv.apiBase, ansiReset)
		return true, false, nil, preset

	case "/system":
		rest := strings.TrimSpace(strings.TrimPrefix(input, fields[0]))
		if rest == "" {
			fmt.Printf("  %sCurrent system prompt:%s %q\n\n", colMuted, ansiReset, (*history)[0].Content)
			return true, false, nil, preset
		}
		(*history)[0].Content = rest
		newPreset.SystemPrompt = rest
		fmt.Printf("  %s*%s  Updated system prompt.\n\n", colMint, ansiReset)
		return true, false, nil, newPreset

	case "/retry":
		if len(*history) < 3 {
			fmt.Printf("  %sNothing to regenerate yet.%s\n\n", colMuted, ansiReset)
			return true, false, nil, preset
		}
		// Pop last assistant message and re-stream.
		*history = (*history)[:len(*history)-1]
		if len(*turns) > 0 {
			*turns = (*turns)[:len(*turns)-1]
		}
		turnCtx, cancelTurn := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		rec, err := streamChatTurn(turnCtx, srv, preset, *history, len(*turns)+1)
		cancelTurn()
		fmt.Println()
		if err != nil {
			if turnCtx.Err() != nil {
				fmt.Printf("  %s[interrupted]%s\n\n", colAmber, ansiReset)
				return true, false, nil, preset
			}
			fmt.Printf("  %serror: %v%s\n\n", colCoral, err, ansiReset)
			return true, false, nil, preset
		}
		*turns = append(*turns, rec)
		*history = append(*history, chatMessage{Role: "assistant", Content: rec.Answer})
		return true, false, nil, preset

	case "/tune":
		updated, savedNow, err := runModelTuner(reader, prof, presetKey, modelLabel, modelSize, globalCfg, preset)
		if err != nil {
			fmt.Printf("  %serror: %v%s\n\n", colCoral, err, ansiReset)
			return true, false, nil, preset
		}
		(*history)[0].Content = updated.SystemPrompt
		needsRestart := updated.ContextSize != preset.ContextSize ||
			updated.GPULayers != preset.GPULayers ||
			updated.FlashAttn != preset.FlashAttn ||
			updated.KVCacheType != preset.KVCacheType ||
			updated.Threads != preset.Threads ||
			(updated.ThinkingMode == "off") != (preset.ThinkingMode == "off")

		if needsRestart {
			fmt.Printf("  %sApplying engine settings (restarting llama-server, keeping chat history)...%s\n", colMuted, ansiReset)
			srv.stop()
			restarted, rerr := launchChatServer(ctx, serverBin, modelPath, mmprojPath, modelLabel, apiPort, updated, runnerArgs)
			if rerr != nil {
				fmt.Printf("  %serror restarting server: %v%s\n\n", colCoral, rerr, ansiReset)
				return true, true, nil, updated
			}
			printChatHeader(modelLabel, mmprojPath, updated, savedNow, restarted, prof)
			return true, false, restarted, updated
		}
		fmt.Printf("  %s*%s  Applied updated sampling/thinking settings live.\n\n", colMint, ansiReset)
		return true, false, nil, updated
	}

	return false, false, nil, preset
}

func printExpandedThinking(rec turnRecord) {
	secs := rec.ThinkDuration.Seconds()
	header := fmt.Sprintf("thinking · turn #%d · %.1fs · %d tokens", rec.Index, secs, rec.ThinkTokens)
	fmt.Printf("\n  %s╭─ %s%s\n", colLavender, header, ansiReset)
	for _, line := range strings.Split(strings.TrimSpace(rec.Thinking), "\n") {
		fmt.Printf("  %s│%s %s%s%s\n", colLavender, ansiReset, colMuted, line, ansiReset)
	}
	fmt.Printf("  %s╰─%s\n\n", colLavender, ansiReset)
}

func waitForServerHealth(ctx context.Context, apiBase, modelName, serverBin string, exitCh <-chan error) error {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	start := time.Now()
	deadline := start.Add(180 * time.Second)

	fmt.Fprintf(os.Stderr, "  %srunner: %s%s\n", colMuted, serverBin, ansiReset)
	sp := ui.StartSpinner(fmt.Sprintf("waking %s in memory...", modelName))

	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			sp.StopFail()
			return ctx.Err()
		case exitErr := <-exitCh:
			sp.StopFail()
			if exitErr != nil {
				return fmt.Errorf("process exited early: %w", exitErr)
			}
			return fmt.Errorf("process exited unexpectedly before becoming healthy")
		default:
		}

		resp, err := client.Get(apiBase + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				sp.StopSuccess(fmt.Sprintf("%s is awake and ready!", modelName))
				return nil
			}
		}

		select {
		case <-ctx.Done():
			sp.StopFail()
			return ctx.Err()
		case exitErr := <-exitCh:
			sp.StopFail()
			if exitErr != nil {
				return fmt.Errorf("process exited early: %w", exitErr)
			}
			return fmt.Errorf("process exited unexpectedly before becoming healthy")
		case <-time.After(300 * time.Millisecond):
		}
	}
	sp.StopFail()
	return fmt.Errorf("timed out after 180s waiting for %s/health", apiBase)
}

// streamChatTurn streams an OpenAI-compatible SSE response from llama-server,
// supporting both native delta.reasoning_content and inline <think>...</think>
// tags with pi-style live thinking indicator + auto-collapse + live tok/s footer.
func streamChatTurn(ctx context.Context, srv *runningServer, preset config.ModelPreset, msgs []chatMessage, turnIdx int) (turnRecord, error) {
	payload := map[string]any{
		"model":          "local",
		"messages":       msgs,
		"stream":         true,
		"temperature":    preset.Temperature,
		"top_p":          preset.TopP,
		"top_k":          preset.TopK,
		"repeat_penalty": preset.RepeatPenalty,
		"timings_per_token": true,
	}
	if preset.MaxTokens > 0 {
		payload["max_tokens"] = preset.MaxTokens
	}
	if strings.EqualFold(preset.ThinkingMode, "off") {
		payload["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return turnRecord{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.apiBase+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return turnRecord{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	turnStart := time.Now()
	waitSpin := ui.StartSpinner("thinking...")
	client := &http.Client{Timeout: 0}
	resp, err := client.Do(req)
	if err != nil {
		waitSpin.StopFail()
		return turnRecord{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		waitSpin.StopFail()
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
		detail := strings.TrimSpace(string(errBody))
		if detail != "" {
			return turnRecord{}, fmt.Errorf("HTTP %d from llama-server: %s", resp.StatusCode, detail)
		}
		return turnRecord{}, fmt.Errorf("HTTP %d from llama-server", resp.StatusCode)
	}

	var thinkBuf strings.Builder
	var answerBuf strings.Builder
	var thinkStart time.Time
	var thinkEnd time.Time
	var answerStart time.Time

	spinStopped := false
	stopWaitSpin := func() {
		if !spinStopped {
			waitSpin.StopSuccess("")
			spinStopped = true
		}
	}

	inInlineThink := false
	thinkStarted := false
	thinkCollapsed := false
	answerStarted := false
	thinkTokens := 0
	outTokens := 0
	promptTokens := 0
	var serverTokPerSec float64
	lastStatusPrint := time.Time{}
	statusTick := 0

	// Lightweight streaming markdown state for clean code fences, inline code & bold.
	inCodeBlock := false
	inInlineCode := false
	inBold := false
	lineBuf := ""
	pendingStar := false
	pendingTicks := 0

	emitInlineChar := func(r rune) {
		if inCodeBlock {
			fmt.Printf("%s%c%s", colCream, r, ansiReset)
			return
		}
		if r == '*' && !inInlineCode {
			if pendingStar {
				pendingStar = false
				inBold = !inBold
				if inBold {
					fmt.Print(ansiBold + colCream)
				} else {
					fmt.Print(ansiReset)
				}
				return
			}
			pendingStar = true
			return
		}
		if pendingStar {
			pendingStar = false
			fmt.Print("*")
		}
		if r == '`' {
			inInlineCode = !inInlineCode
			if inInlineCode {
				fmt.Print(colGlow)
			} else {
				fmt.Print(ansiReset)
				if inBold {
					fmt.Print(ansiBold + colCream)
				}
			}
			return
		}
		fmt.Printf("%c", r)
	}

	closeThinkingUI := func() {
		if !thinkStarted || thinkCollapsed {
			return
		}
		thinkCollapsed = true
		thinkEnd = time.Now()
		dur := thinkEnd.Sub(thinkStart)
		if strings.EqualFold(preset.ThinkingMode, "show") {
			fmt.Printf("\n  %s╰─ thought for %.1fs (%d tok)%s\n", colLavender, dur.Seconds(), thinkTokens, ansiReset)
		} else {
			// Overwrite the live thinking ticker line with a crisp collapsed summary bar.
			fmt.Printf("\r\033[2K  %s▸ Thought for %.1fs (%d tokens)%s  %s— /think to expand%s\n",
				colLavender, dur.Seconds(), thinkTokens, ansiReset, colMuted, ansiReset)
		}
	}

	emitThinking := func(chunk string) {
		if chunk == "" {
			return
		}
		stopWaitSpin()
		if !thinkStarted {
			thinkStarted = true
			thinkStart = time.Now()
			if strings.EqualFold(preset.ThinkingMode, "show") {
				fmt.Printf("  %s╭─ thinking%s\n  %s│%s ", colLavender, ansiReset, colLavender, ansiReset)
			}
		}
		thinkTokens++
		thinkBuf.WriteString(chunk)

		if strings.EqualFold(preset.ThinkingMode, "show") {
			formatted := strings.ReplaceAll(chunk, "\n", "\n  "+colLavender+"│"+ansiReset+" "+colMuted)
			fmt.Printf("%s%s%s", colMuted, formatted, ansiReset)
		} else {
			// Pi-style compact live thinking ticker with dimmed last-line snippet!
			if time.Since(lastStatusPrint) >= 90*time.Millisecond {
				snippet := lastNonEmptySnippet(thinkBuf.String(), 42)
				elapsed := time.Since(thinkStart).Seconds()
				fmt.Printf("\r\033[2K  %s %sthinking%s %s%.1fs · %d tok%s  %s%s%s",
					ui.Frame(statusTick), colLavender, ansiReset,
					colMuted, elapsed, thinkTokens, ansiReset,
					colDim, snippet, ansiReset)
				statusTick++
				lastStatusPrint = time.Now()
			}
		}
	}

	flushAnswerChunk := func(chunk string) {
		if chunk == "" {
			return
		}
		stopWaitSpin()
		if thinkStarted && !thinkCollapsed {
			closeThinkingUI()
		}
		if !answerStarted {
			answerStarted = true
			answerStart = time.Now()
			fmt.Printf("\n%sspore %s>%s ", ansiBold+colMint, colDim, ansiReset)
		}
		outTokens++
		answerBuf.WriteString(chunk)

		// Stream clean terminal output with code fences, inline code, and bold styling.
		for _, r := range chunk {
			if r == '\n' {
				if pendingStar {
					pendingStar = false
					fmt.Print("*")
				}
				trimmed := strings.TrimSpace(lineBuf)
				if strings.HasPrefix(trimmed, "```") {
					pendingTicks = 0
					if !inCodeBlock {
						lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
						inCodeBlock = true
						fmt.Printf("\r\033[2K  %s╭─ %s%s\n  %s│%s ", colGlow, lang, ansiReset, colDim, ansiReset)
					} else {
						inCodeBlock = false
						fmt.Printf("\r\033[2K  %s╰───%s\n", colDim, ansiReset)
					}
				} else {
					for pendingTicks > 0 {
						emitInlineChar('`')
						pendingTicks--
					}
					if inInlineCode || inBold {
						fmt.Print(ansiReset)
						inInlineCode = false
						inBold = false
					}
					fmt.Print("\n")
					if inCodeBlock {
						fmt.Printf("  %s│%s ", colDim, ansiReset)
					}
				}
				lineBuf = ""
				continue
			}
			lineBuf += string(r)
			trimmed := strings.TrimSpace(lineBuf)
			if strings.HasPrefix(trimmed, "```") {
				pendingTicks = 0
				continue
			}
			if (trimmed == "`" || trimmed == "``") && r == '`' {
				pendingTicks++
				continue
			}
			for pendingTicks > 0 {
				emitInlineChar('`')
				pendingTicks--
			}
			emitInlineChar(r)
		}
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var pendingTag string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
			Timings *struct {
				PromptN            int     `json:"prompt_n"`
				PredictedN         int     `json:"predicted_n"`
				PredictedPerSecond float64 `json:"predicted_per_second"`
			} `json:"timings"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if chunk.Usage != nil {
			if chunk.Usage.PromptTokens > 0 {
				promptTokens = chunk.Usage.PromptTokens
			}
			if chunk.Usage.CompletionTokens > 0 {
				outTokens = chunk.Usage.CompletionTokens
			}
		}
		if chunk.Timings != nil {
			if chunk.Timings.PromptN > 0 {
				promptTokens = chunk.Timings.PromptN
			}
			if chunk.Timings.PredictedPerSecond > 0 {
				serverTokPerSec = chunk.Timings.PredictedPerSecond
			}
		}
		if len(chunk.Choices) == 0 {
			continue
		}

		delta := chunk.Choices[0].Delta
		// 1. Native reasoning_content / reasoning field from llama-server (--jinja).
		rc := delta.ReasoningContent
		if rc == "" {
			rc = delta.Reasoning
		}
		if rc != "" {
			emitThinking(rc)
		}

		// 2. Standard content (also handles fallback inline <think>...</think> tags!).
		if delta.Content != "" {
			pendingTag += delta.Content
			for len(pendingTag) > 0 {
				if !inInlineThink {
					if idx := strings.Index(pendingTag, "<think>"); idx >= 0 {
						flushAnswerChunk(pendingTag[:idx])
						pendingTag = pendingTag[idx+len("<think>"):]
						inInlineThink = true
						continue
					}
					// Hold partial prefix of "<think>" at chunk boundary.
					if hold := trailingPrefixMatch(pendingTag, "<think>"); hold > 0 {
						flushAnswerChunk(pendingTag[:len(pendingTag)-hold])
						pendingTag = pendingTag[len(pendingTag)-hold:]
						break
					}
					flushAnswerChunk(pendingTag)
					pendingTag = ""
				} else {
					if idx := strings.Index(pendingTag, "</think>"); idx >= 0 {
						emitThinking(pendingTag[:idx])
						pendingTag = pendingTag[idx+len("</think>"):]
						inInlineThink = false
						closeThinkingUI()
						continue
					}
					if hold := trailingPrefixMatch(pendingTag, "</think>"); hold > 0 {
						emitThinking(pendingTag[:len(pendingTag)-hold])
						pendingTag = pendingTag[len(pendingTag)-hold:]
						break
					}
					emitThinking(pendingTag)
					pendingTag = ""
				}
			}
		}
	}
	if pendingTag != "" {
		if inInlineThink {
			emitThinking(pendingTag)
		} else {
			flushAnswerChunk(pendingTag)
		}
	}
	if thinkStarted && !thinkCollapsed {
		closeThinkingUI()
	}
	if !spinStopped {
		waitSpin.StopFail()
	}
	if inCodeBlock {
		fmt.Printf("\n  %s╰───%s", colDim, ansiReset)
	}
	if inBold || inInlineCode {
		fmt.Print(ansiReset)
	}

	totalDur := time.Since(turnStart)
	thinkDur := time.Duration(0)
	if thinkStarted && !thinkEnd.IsZero() {
		thinkDur = thinkEnd.Sub(thinkStart)
	}
	tokPerSec := serverTokPerSec
	if tokPerSec <= 0 {
		genTokens := thinkTokens + outTokens
		genDur := totalDur
		if !answerStart.IsZero() && thinkTokens == 0 {
			genDur = time.Since(answerStart)
		}
		if genDur.Seconds() > 0 && genTokens > 0 {
			tokPerSec = float64(genTokens) / genDur.Seconds()
		}
	}

	// Pi-style lean status footer under the assistant reply.
	if answerStarted || thinkStarted {
		var parts []string
		if tokPerSec > 0 {
			parts = append(parts, fmt.Sprintf("%.1f tok/s", tokPerSec))
		}
		if thinkTokens > 0 {
			parts = append(parts, fmt.Sprintf("%d thought", thinkTokens))
		}
		if outTokens > 0 {
			parts = append(parts, fmt.Sprintf("%d out", outTokens))
		}
		if promptTokens > 0 && preset.ContextSize > 0 {
			used := promptTokens + outTokens
			pct := 100 * used / preset.ContextSize
			parts = append(parts, fmt.Sprintf("ctx %d/%d (%d%%)", used, preset.ContextSize, pct))
		}
		parts = append(parts, srv.device)
		fmt.Printf("\n  %s%s%s\n", colDim, strings.Join(parts, " · "), ansiReset)
	}

	return turnRecord{
		Index:         turnIdx,
		Thinking:      thinkBuf.String(),
		ThinkDuration: thinkDur,
		ThinkTokens:   thinkTokens,
		Answer:        answerBuf.String(),
		OutTokens:     outTokens,
		PromptTokens:  promptTokens,
		TokensPerSec:  tokPerSec,
		TotalDuration: totalDur,
	}, sc.Err()
}

func lastNonEmptySnippet(s string, maxChars int) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t != "" {
			r := []rune(t)
			if len(r) > maxChars {
				return "..." + string(r[len(r)-(maxChars-3):])
			}
			return t
		}
	}
	return ""
}

func trailingPrefixMatch(s, tag string) int {
	maxCheck := len(tag) - 1
	if len(s) < maxCheck {
		maxCheck = len(s)
	}
	for n := maxCheck; n >= 1; n-- {
		if strings.HasSuffix(s, tag[:n]) {
			return n
		}
	}
	return 0
}

// ensureRunnerBinary resolves a healthy, runnable inference binary. If an
// auto-detected third-party binary (e.g. an LM Studio CUDA backend missing
// DLLs) fails validation, it tries remaining candidates and, if none work in an
// interactive terminal, offers 1-click installation of official llama.cpp.
func ensureRunnerBinary(ctx context.Context, explicit string) (string, error) {
	if explicit != "" {
		return runner.ResolveBinary(explicit)
	}

	var broken []string
	for _, cand := range runner.FindAllCandidates() {
		if err := runner.ValidateBinary(cand); err == nil {
			return cand, nil
		} else {
			broken = append(broken, fmt.Sprintf("%s (%v)", cand, err))
		}
	}

	if !isInteractiveTerminal() {
		if len(broken) > 0 {
			return "", fmt.Errorf("found runner(s) but none could load runtime libraries:\n  %s\nFix by running: spore setup --force",
				strings.Join(broken, "\n  "))
		}
		return runner.ResolveBinary("")
	}

	if len(broken) > 0 {
		fmt.Printf("\n  %sDetected runner(s) could not start due to missing runtime DLLs/libs:%s\n", colAmber, ansiReset)
		for _, b := range broken {
			fmt.Printf("    %s- %s%s\n", colMuted, b, ansiReset)
		}
	} else {
		fmt.Printf("\n  %sNo inference runner (llama-server) found on this machine.%s\n", colAmber, ansiReset)
	}
	ans := strings.ToLower(promptLine(stdinReader, "  Download self-contained official llama.cpp now? [Y/n]: "))
	if ans != "" && ans != "y" && ans != "yes" {
		return "", fmt.Errorf("no working inference runner available (run `spore setup --force` anytime)")
	}
	globalCfg := config.LoadGlobal()
	installed, tag, ierr := runner.InstallLlamaCppWithBackend(ctx, globalCfg.PreferredBackend)
	if ierr != nil {
		return "", fmt.Errorf("auto-install llama.cpp failed: %w", ierr)
	}
	fmt.Printf("  %sInstalled llama.cpp %s -> %s%s\n\n", colMint, tag, installed, ansiReset)
	return installed, nil
}

// cmdSetup installs or checks the managed official llama.cpp runner.
func cmdSetup(args []string) error {
	enableANSI()
	globalCfg := config.LoadGlobal()
	fs := pflag.NewFlagSet("setup", pflag.ExitOnError)
	checkOnly := fs.Bool("check", false, "only report whether a healthy inference runner is available")
	force := fs.Bool("force", false, "download the latest official llama.cpp into ~/.spore/bin/llama.cpp")
	backend := fs.String("backend", globalCfg.PreferredBackend, "GPU backend preference: auto, cuda, vulkan, or cpu")
	fs.Parse(args)

	if !*force {
		for _, cand := range runner.FindAllCandidates() {
			if err := runner.ValidateBinary(cand); err == nil {
				fmt.Printf("  %s*%s  Inference runner ready: %s\n", colMint, ansiReset, cand)
				if *checkOnly {
					return nil
				}
				fmt.Println("  Pass --force (or choose [1] in TUI Setup) to install/update official llama.cpp.")
				return nil
			} else {
				fmt.Printf("  %s!%s  Skipping broken runner %s (%v)\n", colAmber, ansiReset, cand, err)
			}
		}
	}
	if *checkOnly {
		return fmt.Errorf("no healthy inference runner found (run `spore setup --force` to install official llama.cpp)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	binPath, tag, err := runner.InstallLlamaCppWithBackend(ctx, *backend)
	if err != nil {
		return err
	}
	if verr := runner.ValidateBinary(binPath); verr != nil {
		fmt.Printf("  %s!%s  Installed %s but probe reported: %v\n", colAmber, ansiReset, binPath, verr)
	}
	fmt.Printf("  %s*%s  Installed official llama.cpp (%s) -> %s\n", colMint, ansiReset, tag, binPath)
	return nil
}

// stripEnvVar returns a copy of env with any entries matching key removed
// (case-insensitively, so Windows env vars are cleaned reliably).
func stripEnvVar(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		idx := strings.IndexByte(kv, '=')
		if idx > 0 && strings.EqualFold(kv[:idx], key) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// findSiblingMMProj looks for a paired vision projector (mmproj-*.gguf) inside
// the same folder as a local GGUF model so local VLMs work automatically.
func findSiblingMMProj(modelPath string) string {
	dir := filepath.Dir(modelPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var best string
	var bestScore int
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		low := strings.ToLower(e.Name())
		if !strings.HasSuffix(low, ".gguf") || !strings.Contains(low, "mmproj") {
			continue
		}
		score := 1
		if strings.Contains(low, "bf16") || strings.Contains(low, "f16") {
			score = 3
		} else if strings.Contains(low, "q8") {
			score = 2
		}
		if score > bestScore {
			bestScore = score
			best = filepath.Join(dir, e.Name())
		}
	}
	return best
}

// Unused import guard for swarm when needed.
var _ = swarm.InvitePrefix
