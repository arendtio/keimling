package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type Config struct {
	Model, CompactionModel, Mode, Key, SessionPath, VoiceModel, ReviewModel, ApprovalPolicy, Reasoning, BaseURL string
	// AuxiliaryModel is the side-task model: approval review, output filtering,
	// and autopilot supervision. Delegates use the chat model. Empty means
	// those three tasks use the chat model of the run.
	AuxiliaryModel string
	// DecisionModel handles small verdict calls such as the automatic approval
	// review. Any configured model can be selected; empty falls back to the
	// auxiliary model and then the chat model.
	DecisionModel, DecisionProviderID string
	// VisionModel looks at images when a delegate carries one. Empty uses the chat model.
	VisionModel, VisionProviderID string
	// ImageInput is "delegate" to send pictures through delegate even when the
	// chat model can see them. Empty sends the newest picture straight into the
	// chat request.
	ImageInput string
	// PictureQuality is the JPEG quality for shared and pasted pictures, 50..100.
	// Zero means the default of 90.
	PictureQuality int
	// ScreenAutoFrame attaches a fresh screen frame after actions and while a share is active.
	ScreenAutoFrame bool
	// ScreenKeepFrames persists screen frames as chat uploads. Off keeps them ephemeral.
	ScreenKeepFrames bool
	// RealtimeDebug shows live call diagnostics in the Now tab. Off by default.
	RealtimeDebug bool
	// SafetyPauseSeconds is a visible cancelable pause before risky actions. Zero is off.
	SafetyPauseSeconds int
	// Timezone is the IANA zone (e.g. Europe/Berlin) for reported, prompt and
	// exec times. Stored timestamps stay UTC. Empty uses the server's local zone.
	Timezone    string
	timezoneLoc *time.Location
	// SpeechModel is the text-to-speech purpose used to read assistant messages aloud.
	SpeechModel, SpeechProviderID, SpeechVoice string
	// SpeechSpeed is the playback speed multiplier for synthesized speech; 0 uses the model default.
	SpeechSpeed float64
	// SpeechRewrite rewrites assistant text for natural speech with the side-task model before synthesis.
	SpeechRewrite bool
	// Generation purposes select the saved model used by generate_image,
	// generate_video, and generate_audio.
	ImageGenerationModel, ImageGenerationProviderID string
	VideoGenerationModel, VideoGenerationProviderID string
	AudioGenerationModel, AudioGenerationProviderID string
	// IdleSound and IdleNotify fire when a run returns to idle and the window is not focused.
	IdleSound, IdleNotify bool
	// ConversationMode is the mode stored for workspace threads. Agent workers
	// keep their definition mode in Mode and leave this as the shared setting.
	ConversationMode string
	// ApprovalPolicyReplace means ApprovalPolicy is the entire review prompt.
	ApprovalPolicyReplace bool
	// Legacy delegate model fields remain for config/flag compatibility.
	// Profiles use the active chat model; DelegateFast may still select a thread-title model.
	DelegateFast, DelegateBalanced, DelegateDeep string
	PilotModel, PilotReasoning                   string
	ConfigPath                                   string // --config path; used to persist settings
	PublicURL                                    string // public agent base URL for share_file links (optional)
	WorkspaceID                                  string
	WorkspaceRoot                                string
	ThreadID                                     string
	AgentInstanceID                              string
	AgentInstructions                            string
	AllowedWorkspaces                            []string
	Autopilot                                    bool
	AutopilotInstructions                        string // saved global prompt; empty means the factory text
	ToolAsk                                      map[string]bool
	ArtifactProxy                                bool
	// Trace records the exact model-request bodies. One global setting, off by
	// default, so a chat in any workspace can be diagnosed after the fact.
	Trace                                            traceConfig
	ExternalClient                                   *Client
	VoiceProviderID                                  string
	RealtimeModel, RealtimeProviderID, RealtimeVoice string
	HasModelProvider                                 bool
	DisableExternal                                  bool
	Search                                           searchConfig
	Web                                              bool
	// SkillsOff hides the skills.sh search, preview and install tools.
	SkillsOff bool
	// DevcontainerOff keeps exec on the host even when the workspace has a
	// devcontainer config. On by default.
	DevcontainerOff bool
	OutputFilter    bool // side model condenses long exec output and retains tool findings
	CompactParallel bool // parallel leaf distill/summarize (API); off for local models
	// OverrideAgentMode keeps the user mode instead of the definition mode.
	OverrideAgentMode      bool
	MaxSteps, ContextLimit int
	MCPParallel            int // simultaneous MCP calls; 0 means 10
	// WatchesLive means a wake loop runs for this process, so a thread may keep
	// watches. The CLI has none; server and GUI start one.
	WatchesLive bool
}

var errAPIKeyMissing = errors.New("API key not found")

func apiKey() (string, error) {
	if s, err := envOrFile("OPENAI_API_KEY"); err != nil {
		return "", err
	} else if s != "" {
		return s, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(home, ".credentials_openai")
	st, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("%w: OPENAI_API_KEY, OPENAI_API_KEY_FILE, or %s", errAPIKeyMissing, p)
		}
		return "", err
	}
	if st.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("insecure file permissions for %s: chmod 600 %s", p, p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return "", fmt.Errorf("API key file is empty")
	}
	return key, nil
}

type fileConfig struct {
	API struct {
		BaseURL string `json:"base_url"`
		Mode    string `json:"mode"`
		Model   string `json:"model"`
		Key     string `json:"key,omitempty"`
		KeyFile string `json:"key_file,omitempty"`
	} `json:"api"`
	OpenAI struct {
		Key     string `json:"key,omitempty"`
		KeyFile string `json:"key_file,omitempty"`
	} `json:"openai"`
	Features struct {
		WebSearch               *bool           `json:"web_search"`
		DisableExternalServices bool            `json:"disable_external_services"`
		Autopilot               *bool           `json:"autopilot,omitempty"`
		AutopilotInstructions   string          `json:"autopilot_instructions,omitempty"`
		ApprovalPolicy          string          `json:"approval_policy,omitempty"`
		ToolAsk                 map[string]bool `json:"tool_ask,omitempty"`
		ArtifactProxy           bool            `json:"artifact_proxy,omitempty"`
		IdleSound               bool            `json:"idle_sound,omitempty"`
		IdleNotify              bool            `json:"idle_notify,omitempty"`
		OutputFilter            bool            `json:"output_filter,omitempty"`
		SkillsSh                *bool           `json:"skills_sh,omitempty"`
		Devcontainer            *bool           `json:"devcontainer,omitempty"`
	} `json:"features"`
	Reasoning               string                     `json:"reasoning,omitempty"`
	VoiceModel              string                     `json:"voice_model,omitempty"`
	AuxiliaryModel          string                     `json:"auxiliary_model,omitempty"`
	DecisionModel           string                     `json:"decision_model,omitempty"`
	DecisionProviderID      string                     `json:"decision_provider_id,omitempty"`
	VoiceProviderID         string                     `json:"voice_provider_id,omitempty"`
	VisionModel             string                     `json:"vision_model,omitempty"`
	VisionProviderID        string                     `json:"vision_provider_id,omitempty"`
	ImageInput              string                     `json:"image_input,omitempty"`
	PictureQuality          int                        `json:"picture_quality,omitempty"`
	ScreenAutoFrame         *bool                      `json:"screen_auto_frame,omitempty"`
	ScreenKeepFrames        bool                       `json:"screen_keep_frames,omitempty"`
	RealtimeDebug           bool                       `json:"realtime_debug,omitempty"`
	SafetyPauseSeconds      *int                       `json:"safety_pause_seconds,omitempty"`
	SpeechModel             string                     `json:"speech_model,omitempty"`
	SpeechProviderID        string                     `json:"speech_provider_id,omitempty"`
	SpeechVoice             string                     `json:"speech_voice,omitempty"`
	SpeechSpeed             float64                    `json:"speech_speed,omitempty"`
	SpeechRewrite           *bool                      `json:"speech_rewrite,omitempty"`
	ImageGenerationModel    string                     `json:"image_generation_model,omitempty"`
	ImageGenerationProvider string                     `json:"image_generation_provider_id,omitempty"`
	VideoGenerationModel    string                     `json:"video_generation_model,omitempty"`
	VideoGenerationProvider string                     `json:"video_generation_provider_id,omitempty"`
	AudioGenerationModel    string                     `json:"audio_generation_model,omitempty"`
	AudioGenerationProvider string                     `json:"audio_generation_provider_id,omitempty"`
	RealtimeModel           string                     `json:"realtime_model,omitempty"`
	RealtimeProviderID      string                     `json:"realtime_provider_id,omitempty"`
	RealtimeVoice           string                     `json:"realtime_voice,omitempty"`
	ServicesChosen          bool                       `json:"services_chosen,omitempty"`
	Search                  searchConfig               `json:"search,omitempty"`
	MaxSteps                int                        `json:"max_steps,omitempty"`
	MCPParallel             int                        `json:"mcp_parallel,omitempty"`
	ContextLimit            int                        `json:"context_limit,omitempty"`
	Timezone                string                     `json:"timezone,omitempty"`
	Presentation            string                     `json:"presentation"`
	Listen                  string                     `json:"listen"`
	Connect                 string                     `json:"connect"`
	AccessSecret            string                     `json:"access_secret"`
	PublicURL               string                     `json:"public_url"`
	MCPServers              map[string]MCPServerConfig `json:"mcpServers,omitempty"`
	MCPStart                string                     `json:"mcp_start,omitempty"`
	MCP                     mcpPrefsConfig             `json:"mcp,omitempty"`
	ModelProviders          []modelProvider            `json:"model_providers,omitempty"`
	ActiveModelProviderID   string                     `json:"active_model_provider_id,omitempty"`
	Skills                  skillPrefsConfig           `json:"skills,omitempty"`
	// Trace records the exact model-request bodies. One global setting for
	// every workspace and chat, off by default.
	Trace traceConfig `json:"trace,omitempty"`
	// OverrideAgentMode makes the user mode win over an agent definition mode.
	OverrideAgentMode bool `json:"override_agent_mode,omitempty"`
}

func resolveTimezone(name string) (*time.Location, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return time.Local, nil
	}
	return time.LoadLocation(name)
}

// setTimezone validates an IANA timezone name and updates the reporting location.
func (c *Config) setTimezone(name string) error {
	loc, err := resolveTimezone(name)
	if err != nil {
		return err
	}
	c.Timezone = strings.TrimSpace(name)
	c.timezoneLoc = loc
	return nil
}

func (c *Config) reportLocation() *time.Location {
	if c != nil && c.timezoneLoc != nil {
		return c.timezoneLoc
	}
	return time.Local
}

func readConfiguration(path string) (fileConfig, error) {
	var cfg fileConfig
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return cfg, nil
	}
	if e != nil {
		return cfg, e
	}
	e = json.Unmarshal(b, &cfg)
	return cfg, e
}

// updateConfiguration read-modify-writes path at mode 0600 (secrets may be stored inline).
func updateConfiguration(path string, mut func(*fileConfig)) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("config path is empty")
	}
	cfg, err := readConfiguration(path)
	if err != nil {
		return err
	}
	mut(&cfg)
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
func readKeyFile(path string) (string, error) {
	st, e := os.Stat(path)
	if e != nil {
		return "", e
	}
	if st.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("insecure key-file permissions: chmod 600 %s", path)
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return "", e
	}
	return strings.TrimSpace(string(b)), nil
}
func normalizeBaseURL(raw string) (string, error) {
	u, e := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if e != nil {
		return "", e
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("invalid API base URL")
	}
	if u.Path == "" {
		u.Path = "/v1"
	}
	return strings.TrimRight(u.String(), "/"), nil
}
func main() {
	// Command verbs address a running server (ls, send, stop, wait, approvals,
	// approve, attach). Without one, the flag-driven modes below are unchanged.
	// shortcut: a verb needs --connect; it does not start a local supervisor yet.
	if handled, err := runVerb(os.Args[1:], os.Stdout, os.Stderr); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	configPath := flag.String("config", "", "JSON configuration path (default ~/.config/keimling/config.json, or %AppData%\\keimling\\config.json on Windows)")
	baseURL := flag.String("base-url", "", "Responses API base URL, e.g. http://localhost:8080/v1")
	keyFile := flag.String("api-key-file", "", "Model provider API key file (optional for custom providers)")
	openaiKeyFile := flag.String("openai-api-key-file", "", "OpenAI key file for external web search and transcription")
	disableExternal := flag.Bool("disable-external-services", false, "Disable OpenAI web search and transcription")
	checkModel := flag.Bool("check-model", true, "Check the model identifier against /models at startup")
	apiMode := flag.String("api-mode", "responses", "Only responses is supported")
	model := flag.String("model", "gpt-6-luna", "OpenAI model (Responses API)")
	compactionModel := flag.String("compaction-model", "", "Optional model for compaction (uses same API endpoint and credentials)")
	auxiliaryModel := flag.String("auxiliary-model", "", "Model for approval review, output filter, and autopilot supervision (empty: the chat model)")
	decisionModel := flag.String("decision-model", "", "Model for small decisions such as automatic approval review (empty: the auxiliary model, else the chat model)")
	reviewModel := flag.String("review-model", "", "Model for automatic approval review (empty: the auxiliary model, else the chat model)")
	approvalPolicy := flag.String("approval-policy", "", "Optional path to additional approval policy text")
	reasoning := flag.String("reasoning", "high", "Reasoning effort: low, medium, high, xhigh, max")
	delegateFast := flag.String("delegate-fast-model", "", "Legacy model for automatic thread titles; delegates use the active chat model")
	delegateBalanced := flag.String("delegate-balanced-model", "", "Deprecated; delegate profiles use the active chat model")
	delegateDeep := flag.String("delegate-deep-model", "", "Deprecated; delegate profiles use the active chat model")
	pilot := flag.Bool("autopilot", false, "Enable autonomous task supervisor")
	pilotModel := flag.String("autopilot-model", "", "Autopilot supervisor model (empty: the auxiliary model, else the chat model)")
	pilotReasoning := flag.String("autopilot-reasoning", "high", "Autopilot reasoning effort")
	mode := flag.String("mode", "auto", "ask, auto, or yolo")
	web := flag.Bool("web", true, "Enable OpenAI web search")
	ctxLimit := flag.Int("context-limit", 128000, "Context window token budget for two-stage compaction")
	compactParallel := flag.Bool("compact-parallel", true, "Run distill/summarize leaf renders in parallel (disable for single local models)")
	steps := flag.Int("max-steps", 200, "Maximum API rounds per user task")
	session := flag.String("session", "", "Session file (JSONL); default: workspace thread under ~/.local/share/keimling")
	workspaceFlag := flag.String("workspace", "", "Workspace id (default: resolve from CWD / gui-prefs / global)")
	agentInstanceFlag := flag.String("agent-instance", "", "Run as worker for this agent instance id")
	resume := flag.Bool("resume", true, "Resume last session (default: true)")
	voiceModel := flag.String("voice-model", "", "Transcription model (empty keeps transcription off)")
	uiMode := flag.Bool("ui", false, "Force native WebView UI (fail if unavailable)")
	cliMode := flag.Bool("cli", false, "Force shell client")
	serverMode := flag.Bool("server", false, "Run HTTP agent server only")
	showVersion := flag.Bool("version", false, "Print the build commit and exit")
	listenAddr := flag.String("listen", "", "HTTP listen address (required with --server), e.g. 0.0.0.0:7420")
	connectURL := flag.String("connect", "", "Connect to remote Keimling (URL, or name/id from connections.json)")
	accessSecret := flag.String("access-secret", "", "Shared secret for agent HTTP API/UI")
	publicURL := flag.String("public-url", "", "Public base URL for share_file links (e.g. https://keimling.example.com)")
	oneshot := flag.Bool("oneshot", false, "Read one message from stdin, run it, and exit")
	priorResult := flag.String("prior-result", "", "JSON file of one tool result to store before --oneshot")
	exportAgents := flag.String("export-agents", "", "Write every saved agent definition into this directory as .agents/<role>/AGENT.md and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(versionLine())
		return
	}
	if dir := strings.TrimSpace(*exportAgents); dir != "" {
		n, err := exportAgentRecipes(dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("exported %d definitions to %s\n", n, dir)
		return
	}
	if *oneshot {
		if *uiMode || *serverMode {
			fmt.Fprintln(os.Stderr, "--oneshot runs in the terminal")
			os.Exit(2)
		}
		*cliMode = true
	}
	if *apiMode != "responses" {
		fmt.Fprintln(os.Stderr, "only --api-mode responses is supported")
		os.Exit(2)
	}
	if *configPath == "" {
		*configPath = filepath.Join(keimlingConfigDir(), "config.json")
	}
	spendConfigFile = *configPath
	fc, e := readConfiguration(*configPath)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(2)
	}
	tzLoc, tzErr := resolveTimezone(fc.Timezone)
	if tzErr != nil {
		fmt.Fprintln(os.Stderr, "timezone:", tzErr)
		os.Exit(2)
	}
	changed := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { changed[f.Name] = true })
	if !changed["listen"] && fc.Listen != "" {
		*listenAddr = fc.Listen
	}
	if !*oneshot && !changed["connect"] && fc.Connect != "" {
		*connectURL = fc.Connect
	}
	if !changed["access-secret"] && fc.AccessSecret != "" {
		*accessSecret = fc.AccessSecret
	}
	if !changed["public-url"] && fc.PublicURL != "" {
		*publicURL = fc.PublicURL
	}
	if !changed["access-secret"] && strings.TrimSpace(*accessSecret) == "" {
		if s, err := accessSecretFromEnv(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		} else if s != "" {
			*accessSecret = s
		}
	}
	presentation, perr := resolvePresentation(fc.Presentation, *uiMode, *cliMode, *serverMode)
	if perr != nil {
		fmt.Fprintln(os.Stderr, perr)
		os.Exit(2)
	}
	if !*oneshot && presentation != presentationServer {
		if u, sec, ok := resolveConnectReference(*configPath, *connectURL); ok {
			*connectURL = u
			if strings.TrimSpace(*accessSecret) == "" && sec != "" {
				*accessSecret = sec
			}
		}
		if err := applyGuiPrefsConnect(*configPath, connectURL, accessSecret, changed["connect"]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if err := applyClientConnectionsConnect(*configPath, connectURL, accessSecret, changed["connect"]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	if presentation == presentationServer {
		if err := validateServerListen(*listenAddr, *accessSecret); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if !*oneshot && strings.TrimSpace(*connectURL) != "" {
		if presentation == presentationServer {
			fmt.Fprintln(os.Stderr, "--connect cannot be combined with --server")
			os.Exit(2)
		}
		_ = upsertClientRemote(*configPath, "", *connectURL, *accessSecret)
		_ = mergeGuiPrefsConnect(*configPath, *connectURL, *accessSecret)
		wantGUI := presentation == presentationUI || presentation == presentationAuto
		if wantGUI {
			if err := runGUIRemote(*connectURL, *accessSecret, *configPath); err != nil {
				if presentation == presentationUI {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				fmt.Fprintln(os.Stderr, "GUI unavailable, falling back to CLI:", err)
			} else {
				return
			}
		}
		if err := runRemoteCLI(*connectURL, *accessSecret); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	credKey, credErr := apiKey()
	if errors.Is(credErr, errAPIKeyMissing) {
		credKey = ""
	} else if credErr != nil {
		fmt.Fprintln(os.Stderr, credErr)
		os.Exit(1)
	}
	if err := prepareStartupServices(*configPath, &fc, credKey); err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(1)
	}
	if !changed["base-url"] && fc.API.BaseURL != "" {
		*baseURL = fc.API.BaseURL
	}
	if !changed["model"] && fc.API.Model != "" {
		*model = fc.API.Model
	}
	// Prefer inline config keys over key_file so UI-persisted secrets stick.
	if !changed["api-key-file"] && fc.API.KeyFile != "" && strings.TrimSpace(fc.API.Key) == "" {
		*keyFile = fc.API.KeyFile
	}
	if !changed["openai-api-key-file"] && fc.OpenAI.KeyFile != "" && strings.TrimSpace(fc.OpenAI.Key) == "" {
		*openaiKeyFile = fc.OpenAI.KeyFile
	}
	if !changed["mode"] && fc.API.Mode != "" {
		*mode = fc.API.Mode
	}
	custom := strings.TrimSpace(*baseURL) != "" && strings.TrimRight(*baseURL, "/") != defaultBaseURL
	if *baseURL == "" {
		*baseURL = defaultBaseURL
	}
	resolvedURL, e := normalizeBaseURL(*baseURL)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(2)
	}
	custom = resolvedURL != defaultBaseURL
	parsedBase, _ := url.Parse(resolvedURL)
	if parsedBase.Scheme == "http" && parsedBase.Hostname() != "localhost" && parsedBase.Hostname() != "127.0.0.1" && parsedBase.Hostname() != "::1" {
		fmt.Fprintln(os.Stderr, "WARNING: remote HTTP API endpoint is not encrypted; API keys and prompts may be exposed. Prefer HTTPS.")
	}
	if !changed["web"] && fc.Features.WebSearch != nil {
		*web = *fc.Features.WebSearch
	}
	if !changed["disable-external-services"] {
		*disableExternal = fc.Features.DisableExternalServices
	}
	if !changed["autopilot"] && fc.Features.Autopilot != nil {
		*pilot = *fc.Features.Autopilot
	}
	if !changed["reasoning"] && strings.TrimSpace(fc.Reasoning) != "" {
		*reasoning = strings.TrimSpace(fc.Reasoning)
	}
	if !changed["voice-model"] && strings.TrimSpace(fc.VoiceModel) != "" {
		*voiceModel = strings.TrimSpace(fc.VoiceModel)
	}
	if !changed["auxiliary-model"] && strings.TrimSpace(fc.AuxiliaryModel) != "" {
		*auxiliaryModel = strings.TrimSpace(fc.AuxiliaryModel)
	}
	if !changed["decision-model"] && strings.TrimSpace(fc.DecisionModel) != "" {
		*decisionModel = strings.TrimSpace(fc.DecisionModel)
	}
	if !changed["max-steps"] && fc.MaxSteps > 0 {
		*steps = fc.MaxSteps
	}
	if !changed["context-limit"] && fc.ContextLimit >= 1000 {
		*ctxLimit = fc.ContextLimit
	}
	if *disableExternal {
		*web = false
	}
	if *mode != "ask" && *mode != "auto" && *mode != "yolo" {
		fmt.Fprintln(os.Stderr, "--mode must be ask, auto, or yolo")
		os.Exit(2)
	}
	if *steps < 1 {
		fmt.Fprintln(os.Stderr, "--max-steps must be positive")
		os.Exit(2)
	}
	policyText := ""
	policyReplace := false
	if *approvalPolicy != "" {
		pb, e := os.ReadFile(*approvalPolicy)
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(2)
		}
		policyText = string(pb)
		policyReplace = strings.TrimSpace(policyText) != ""
	} else if t := strings.TrimSpace(fc.Features.ApprovalPolicy); t != "" {
		policyText = t
		policyReplace = true
	}
	key := ""
	var err error
	if *keyFile != "" {
		key, err = readKeyFile(*keyFile)
	} else if k := strings.TrimSpace(fc.API.Key); k != "" {
		key = k
	} else if !custom {
		key, err = apiKey()
		if errors.Is(err, errAPIKeyMissing) {
			key = ""
			err = nil
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *openaiKeyFile != "" {
		k, keyErr := readKeyFile(*openaiKeyFile)
		if keyErr != nil {
			fmt.Fprintln(os.Stderr, keyErr)
			os.Exit(1)
		}
		if fc.Search.Kind == "" || fc.Search.Kind == "openai" {
			fc.Search.Kind = "openai"
			fc.Search.APIKey = k
		}
	}
	if !fc.Search.enabled() {
		*web = false
	}
	if *disableExternal {
		*web = false
	}
	wsIDPref := strings.TrimSpace(*workspaceFlag)
	if *oneshot {
		wsIDPref = ""
	} else if wsIDPref == "" {
		wsIDPref = strings.TrimSpace(os.Getenv("KEIMLING_WORKSPACE"))
	}
	if !*oneshot && wsIDPref == "" {
		if gp, e := readGuiPrefs(*configPath); e == nil {
			wsIDPref = strings.TrimSpace(gp.WorkspaceID)
		}
	}

	// One process serves the UI and runs the workspaces. A worker role is an
	// old child of this binary; it must not start another host.
	if !isWorkerRole() {
		if presentation == presentationServer {
			if err := runHostServer(*listenAddr, *accessSecret, *configPath, wsIDPref); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
		if presentation == presentationUI || presentation == presentationAuto {
			if err := runHostGUI(*accessSecret, *configPath, wsIDPref); err != nil {
				if presentation == presentationUI {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				fmt.Fprintln(os.Stderr, "GUI unavailable, falling back to CLI:", err)
			} else {
				return
			}
		}
	}

	externalClient := NewClient("")
	if !*disableExternal && fc.Search.Kind == "openai" {
		externalClient.APIKey = fc.Search.APIKey
		if u := strings.TrimSpace(fc.Search.URL); u != "" {
			if nu, e := normalizeBaseURL(u); e == nil {
				externalClient.BaseURL = nu
			}
		}
	}
	voiceProviderID := strings.TrimSpace(fc.VoiceProviderID)
	realtimeProviderID := strings.TrimSpace(fc.RealtimeProviderID)
	if *disableExternal {
		externalClient = nil
		voiceProviderID = ""
		realtimeProviderID = ""
	}

	var (
		ws                WorkspaceMeta
		threadID          string
		sessPath          string
		agentInstanceID   string
		agentInstructions string
		allowedWorkspaces []string
	)
	if id := strings.TrimSpace(*agentInstanceFlag); id != "" {
		inst, e := readAgentInstanceMeta(id)
		if e != nil {
			fmt.Fprintln(os.Stderr, "agent-instance:", e)
			os.Exit(1)
		}
		recipe, e := readAgentRecipe(inst.RecipeID)
		if e != nil {
			fmt.Fprintln(os.Stderr, "agent recipe:", e)
			os.Exit(1)
		}
		m, e := readWorkspaceMeta(inst.CurrentWorkspace)
		if e != nil {
			fmt.Fprintln(os.Stderr, "agent workspace:", e)
			os.Exit(1)
		}
		if e := os.Chdir(m.Root); e != nil {
			fmt.Fprintln(os.Stderr, "chdir workspace:", e)
			os.Exit(1)
		}
		ws = m
		threadID = "main"
		sessPath = agentInstanceSessionPath(inst.ID)
		agentInstanceID = inst.ID
		agentInstructions = recipe.Instructions
		allowedWorkspaces = append([]string{}, inst.Workspaces...)
		if recipe.Model != "" && !changed["model"] {
			*model = recipe.Model
		}
		inst.Status = agentStatusIdle
		_ = writeAgentInstanceMeta(inst)
	} else if wsIDPref != "" {
		m, e := readWorkspaceMeta(wsIDPref)
		if e != nil {
			fmt.Fprintln(os.Stderr, "workspace:", e)
			os.Exit(1)
		}
		if e := os.Chdir(m.Root); e != nil {
			fmt.Fprintln(os.Stderr, "chdir workspace:", e)
			os.Exit(1)
		}
		tid, sp, e := ensureActiveThread(m.ID)
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		ws, threadID, sessPath = m, tid, sp
		_ = writeWorkspaceMeta(m)
	} else {
		cwd, _ := os.Getwd()
		m, tid, sp, e := resolveStartupWorkspace(cwd)
		if e != nil {
			fmt.Fprintln(os.Stderr, "workspace:", e)
			os.Exit(1)
		}
		ws, threadID, sessPath = m, tid, sp
	}
	if agentInstanceID == "" && !*oneshot {
		_ = mergeGuiPrefsWorkspace(*configPath, ws.ID)
	}
	if *session == "" {
		*session = sessPath
	}

	journal, err := OpenJournal(*session, *resume)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer journal.Close()
	c := Config{Model: *model, CompactionModel: *compactionModel, Mode: *mode, Key: key, SessionPath: *session, VoiceModel: *voiceModel, VoiceProviderID: voiceProviderID, RealtimeModel: strings.TrimSpace(fc.RealtimeModel), RealtimeProviderID: realtimeProviderID, RealtimeVoice: strings.TrimSpace(fc.RealtimeVoice), HasModelProvider: len(fc.ModelProviders) > 0, DisableExternal: *disableExternal, Search: fc.Search, Web: *web, SkillsOff: fc.Features.SkillsSh != nil && !*fc.Features.SkillsSh, CompactParallel: *compactParallel, MaxSteps: *steps, ContextLimit: *ctxLimit, MCPParallel: mcpParallelLimit(fc.MCPParallel), ReviewModel: *reviewModel, ApprovalPolicy: policyText, ApprovalPolicyReplace: policyReplace, ToolAsk: fc.Features.ToolAsk, ArtifactProxy: fc.Features.ArtifactProxy, Trace: fc.Trace, Reasoning: *reasoning, BaseURL: resolvedURL, DelegateFast: *delegateFast, DelegateBalanced: *delegateBalanced, DelegateDeep: *delegateDeep, Autopilot: *pilot, AutopilotInstructions: strings.TrimSpace(fc.Features.AutopilotInstructions), ExternalClient: externalClient, PilotModel: *pilotModel, PilotReasoning: *pilotReasoning, ConfigPath: *configPath, PublicURL: strings.TrimRight(strings.TrimSpace(*publicURL), "/"), WorkspaceID: ws.ID, WorkspaceRoot: ws.Root, ThreadID: threadID, AgentInstanceID: agentInstanceID, AgentInstructions: agentInstructions, AllowedWorkspaces: allowedWorkspaces, OverrideAgentMode: fc.OverrideAgentMode}
	a := &Agent{Cfg: c, Client: NewClient(key), Journal: journal, History: journal.History, Shares: newFileShareHub(), Skills: LoadSkillRegistry(ws.Root), MCP: NewMCPManager(), Credentials: NewCredentialBroker(*configPath)}
	a.Cfg.Timezone = strings.TrimSpace(fc.Timezone)
	a.Cfg.timezoneLoc = tzLoc
	a.Client.Spend = agentSpendHook(a)
	a.Cfg.ConversationMode = a.Cfg.Mode
	a.Cfg.AuxiliaryModel = strings.TrimSpace(*auxiliaryModel)
	a.Cfg.DecisionModel = strings.TrimSpace(*decisionModel)
	a.Cfg.VisionModel = strings.TrimSpace(fc.VisionModel)
	a.Cfg.DecisionModel = strings.TrimSpace(fc.DecisionModel)
	a.Cfg.DecisionProviderID = strings.TrimSpace(fc.DecisionProviderID)
	a.Cfg.VisionProviderID = strings.TrimSpace(fc.VisionProviderID)
	a.Cfg.ImageInput = strings.TrimSpace(fc.ImageInput)
	a.Cfg.PictureQuality = fc.PictureQuality
	setPictureQuality(fc.PictureQuality)
	a.Cfg.ScreenAutoFrame = fc.ScreenAutoFrame == nil || *fc.ScreenAutoFrame
	a.Cfg.ScreenKeepFrames = fc.ScreenKeepFrames
	a.Cfg.RealtimeDebug = fc.RealtimeDebug
	a.Cfg.SafetyPauseSeconds = 2
	if fc.SafetyPauseSeconds != nil {
		a.Cfg.SafetyPauseSeconds = *fc.SafetyPauseSeconds
	}
	if a.Cfg.SafetyPauseSeconds < 0 {
		a.Cfg.SafetyPauseSeconds = 0
	}
	if a.Cfg.SafetyPauseSeconds > 10 {
		a.Cfg.SafetyPauseSeconds = 10
	}
	setScreenFrameOptions(a.Cfg.ScreenAutoFrame, a.Cfg.ScreenKeepFrames)
	a.Cfg.SpeechModel = strings.TrimSpace(fc.SpeechModel)
	a.Cfg.SpeechProviderID = strings.TrimSpace(fc.SpeechProviderID)
	a.Cfg.SpeechVoice = strings.TrimSpace(fc.SpeechVoice)
	a.Cfg.SpeechSpeed = fc.SpeechSpeed
	a.Cfg.SpeechRewrite = fc.SpeechRewrite == nil || *fc.SpeechRewrite
	a.Cfg.ImageGenerationModel = strings.TrimSpace(fc.ImageGenerationModel)
	a.Cfg.ImageGenerationProviderID = strings.TrimSpace(fc.ImageGenerationProvider)
	a.Cfg.VideoGenerationModel = strings.TrimSpace(fc.VideoGenerationModel)
	a.Cfg.VideoGenerationProviderID = strings.TrimSpace(fc.VideoGenerationProvider)
	a.Cfg.AudioGenerationModel = strings.TrimSpace(fc.AudioGenerationModel)
	a.Cfg.AudioGenerationProviderID = strings.TrimSpace(fc.AudioGenerationProvider)
	a.Cfg.IdleSound = fc.Features.IdleSound
	a.Cfg.IdleNotify = fc.Features.IdleNotify
	a.Cfg.OutputFilter = fc.Features.OutputFilter
	a.Cfg.DevcontainerOff = fc.Features.Devcontainer != nil && !*fc.Features.Devcontainer
	a.applyDefinitionApproval()
	if ch, chErr := loadCharter(*session); chErr == nil {
		a.Charter = ch
	} else {
		a.Charter = &Charter{Version: charterVersion}
	}
	if *resume {
		a.restoreActiveBranch()
	}
	a.Client.BaseURL = resolvedURL
	if c.PublicURL != "" {
		a.Shares.SetPublicBase(c.PublicURL)
	}
	if err := a.Credentials.TryUnlockFromEnv(); err != nil {
		fmt.Fprintln(os.Stderr, "credential vault:", err)
		os.Exit(1)
	}
	if !*oneshot && a.Credentials.Exists() && !a.Credentials.Unlocked() {
		if err := promptUnlockCredentials(a.Credentials); err != nil {
			fmt.Fprintln(os.Stderr, "credential vault:", err)
			// Non-fatal for headless without password: tools needing secrets will fail until unlock via API.
			fmt.Fprintln(os.Stderr, "continuing with vault locked; unlock via Settings or KEIMLING_VAULT_PASSWORD")
		}
	}
	sessionCtx, sessionCancel := context.WithCancel(context.Background())
	a.SessionCtx = sessionCtx
	defer sessionCancel()
	// A start script can wait on a sign-in. A oneshot needs the servers first.
	// Every other mode serves the UI while the script is still running.
	if *oneshot {
		a.startMCP(sessionCtx)
	} else {
		go a.startMCP(sessionCtx)
	}
	defer a.MCP.Close()
	a.LastTaskMessage, a.ResumeAvailable = pendingTask(c.SessionPath)
	if *disableExternal {
		a.Cfg.ExternalClient = nil
		a.Cfg.VoiceProviderID = ""
		a.Cfg.Web = false
	}
	if !a.Cfg.HasModelProvider {
		fmt.Fprintln(os.Stderr, "WARNING: no model provider is configured. Chat cannot call a model until one is added.")
	}
	if *checkModel && a.Cfg.HasModelProvider {
		if checkErr := performStartupCheck(a.Client, c.Model); checkErr != nil {
			if strings.Contains(checkErr.Error(), "not found in provider catalog") {
				fmt.Fprintln(os.Stderr, "Model validation failed:", checkErr)
				os.Exit(2)
			}
			fmt.Fprintln(os.Stderr, "WARNING:", checkErr, "(continuing; use --check-model=false to disable check)")
		} else {
			fmt.Println("Model validated:", c.Model)
		}
	}
	if presentation == presentationServer {
		if err := runAppServer(*listenAddr, *accessSecret, a); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *oneshot {
		fmt.Printf("keimling | %s | mode=%s | web=%v\nWorkspace: %s (%s)\nThread: %s\nSession: %s\n", c.Model, c.Mode, c.Web, c.WorkspaceID, c.WorkspaceRoot, c.ThreadID, c.SessionPath)
		if err := runOneshot(a, *priorResult); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	runInteractiveCLI(a)
}

func runInteractiveCLI(a *Agent) {
	input := bufio.NewReader(os.Stdin)
	_, _, voiceErr := a.voiceClient()
	voiceHint := "F1/Space/Enter on empty prompt: record; F1/Space/Enter: stop; Enter: send draft"
	if voiceErr != nil {
		voiceHint = voiceErr.Error() + "; set a voice provider and model in Settings"
	}
	fmt.Printf("keimling | %s | mode=%s | web=%v\nWorkspace: %s (%s)\nThread: %s\nSession: %s\n%s; /newchat, /mode, /status, /help, /exit\n", a.Cfg.Model, a.Cfg.Mode, a.Cfg.Web, a.Cfg.WorkspaceID, a.Cfg.WorkspaceRoot, a.Cfg.ThreadID, a.Cfg.SessionPath, voiceHint)
	for {
		discardPendingInput()
		voiceClient, voiceModelName, _ := a.voiceClient()
		line, err := readInteractiveLine(input, voiceClient, voiceModelName)
		if err != nil {
			fmt.Println()
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if line == "/exit" || line == "/quit" {
			return
		}
		if line == "/help" {
			printHelp(voiceErr == nil)
			continue
		}
		if line == "/mode" {
			fmt.Println("Mode:", a.Cfg.Mode, "(use /mode ask|auto|yolo)")
			continue
		}
		if strings.HasPrefix(line, "/mode ") {
			m := strings.TrimSpace(strings.TrimPrefix(line, "/mode "))
			if m == "ask" || m == "auto" || m == "yolo" {
				a.Cfg.Mode = m
				fmt.Println("mode:", m)
			} else {
				fmt.Println("ask, auto, or yolo")
			}
			continue
		}
		if line == "/compact" || strings.HasPrefix(line, "/compact ") {
			level := "hard"
			extra := strings.TrimSpace(strings.TrimPrefix(line, "/compact"))
			if extra == "soft" {
				fmt.Println("Soft compaction removed; use /compact")
				continue
			}
			ctx, cancel := context.WithCancel(context.Background())
			err := a.compactContext(ctx, level, extra)
			cancel()
			if err != nil {
				fmt.Println("Compaction:", err)
			}
			continue
		}
		if line == "/autopilot" || strings.HasPrefix(line, "/autopilot ") {
			setAutopilot(a, strings.TrimSpace(strings.TrimPrefix(line, "/autopilot")))
			continue
		}
		if line == "/status" {
			printStatus(a)
			continue
		}
		if line == "/skills" || strings.HasPrefix(line, "/skills ") {
			handleSkillsCommand(a, strings.TrimSpace(strings.TrimPrefix(line, "/skills")))
			continue
		}
		if line == "/mcp" || strings.HasPrefix(line, "/mcp ") {
			handleMCPCommand(a, strings.TrimSpace(strings.TrimPrefix(line, "/mcp")))
			continue
		}
		if line == "/newchat" {
			if err := a.NewChat(); err != nil {
				fmt.Println("New chat:", err)
			} else {
				fmt.Println("New session started. Previous session archived.")
			}
			continue
		}
		if strings.HasPrefix(line, "/transcribe ") {
			fmt.Println("Use F1 or /voice to record audio.")
			continue
		}
		if line == "/resume" || line == "/continue" {
			if !a.ResumeAvailable {
				fmt.Println("No unfinished task to resume.")
				continue
			}
			line = "" // resume without writing a synthetic user message
		} else if strings.HasPrefix(line, "/") {
			fmt.Println("Unknown command")
			continue
		}
		if !a.Cfg.HasModelProvider {
			fmt.Fprintln(os.Stderr, "no model provider is configured")
			continue
		}
		line = a.bindChatFiles(line)
		signalCtx, signalStop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		ctx, cancel := context.WithCancel(signalCtx)
		control := newTaskControl(cancel)
		if line != "" {
			a.LastTaskMessage = line
		}
		a.ResumeAvailable = true
		a.Control = control
		activeControl = control
		go func() { control.done <- a.Run(ctx, line, input); close(control.finished) }()
		// One UI reader at a time. When an approval or PTY needs stdin,
		// the editor yields ownership and is recreated afterwards.
		running := true
		for running {
			select {
			case err = <-control.done:
				running = false
				continue
			default:
			}
			voiceClient, voiceModelName, _ := a.voiceClient()
			text, readErr := readInteractiveLine(input, voiceClient, voiceModelName)
			if readErr == errAgentIdle {
				continue
			}
			if readErr == errApprovalPending {
				req := <-control.approvals
				answer := readApproval(ctx)
				control.state.Store(0)
				req.response <- answer
				continue
			}
			if readErr == errUIHandoff {
				// Wait until foreground interaction releases the terminal.
				for control.state.Load() != 0 {
					time.Sleep(25 * time.Millisecond)
				}
				continue
			}
			if readErr != nil {
				cancel()
				err = readErr
				running = false
				break
			}
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			if text == "/autopilot" || strings.HasPrefix(text, "/autopilot ") {
				setAutopilot(a, strings.TrimSpace(strings.TrimPrefix(text, "/autopilot")))
				continue
			}
			if text == "/stop" {
				cancel()
				fmt.Println("Stop requested")
				continue
			}
			if text == "/compact" || strings.HasPrefix(text, "/compact ") {
				guidance := strings.TrimSpace(strings.TrimPrefix(text, "/compact"))
				if guidance == "soft" {
					fmt.Println("Soft compaction removed; use /compact")
					continue
				}
				select {
				case control.events <- controlEvent{kind: "compact", text: guidance}:
					fmt.Println("Compaction queued")
				default:
					fmt.Println("Steering queue is full")
				}
				continue
			}
			select {
			case control.events <- controlEvent{kind: "steer", text: text}:
				fmt.Println("Steering queued")
			default:
				fmt.Println("Steering queue is full")
			}
		}
		cancel()
		signalStop()
		activeControl = nil
		a.Control = nil
		if a.TaskDone || a.TaskBlocked || (err == nil && !a.TaskActive) {
			a.ResumeAvailable = false
		}
		if err != nil && err != context.Canceled {
			fmt.Fprintln(os.Stderr, "Agent:", err)
		}
	}
}

func printHelp(voiceOn bool) {
	fmt.Println("\n\033[1mCommands\033[0m")
	fmt.Println("  /help             Show this help")
	fmt.Println("  /status           Show model, context estimate, tokens and settings")
	fmt.Println("  @path             Refer to a file. It stays where it is")
	fmt.Println("  /skills           List installed Agent Skills")
	fmt.Println("  /skills search Q  Search the web for public skills")
	fmt.Println("  /skills preview N|URL  Download full skill folder for review")
	fmt.Println("  /skills review    AI safety/dependency review of last preview")
	fmt.Println("  /skills install --preview  Install last previewed skill")
	fmt.Println("  /skills check NAME   Compare installed skill to its origin URL")
	fmt.Println("  /skills update NAME  Re-download skill when an update is available")
	fmt.Println("  /skills remove NAME  Delete an installed (writable) skill")
	fmt.Println("  /skills add PATH  Install skill from local directory or SKILL.md")
	fmt.Println("  /mcp              List MCP servers (backend clients; no browser CORS)")
	fmt.Println("  /mcp reload       Reconnect MCP servers from mcp.json")
	fmt.Println("  /mcp add NAME -- CMD… | --url URL   Persist to the user keimling/mcp.json")
	fmt.Println("  /mcp remove NAME  Remove a configured MCP server")
	fmt.Println("  /mode             Show current approval mode")
	fmt.Println("  /mode auto        Review commands; ask before sensitive changes")
	fmt.Println("  /mode ask         Confirm changing commands")
	fmt.Println("  /mode yolo        Run without approvals (unsafe)")
	fmt.Println("  /compact          Refresh project charter; shrink recent model tail")
	fmt.Println("  /compact soft     Deprecated (use /compact)")
	fmt.Println("  /compact <text>   Charter refresh with extra guidance")
	fmt.Println("  /newchat          Archive conversation and start fresh")
	fmt.Println("  /stop             Cancel current work without exiting")
	fmt.Println("  /resume           Resume unfinished task without a new user message")
	fmt.Println("  /continue         Alias for /resume")
	fmt.Println("  /autopilot on|off Enable/disable task supervision (default off)")
	fmt.Println("  Ctrl+G            Toggle autopilot while typing (PTY excluded)")
	fmt.Println("  During work: type a message to steer the next step")
	fmt.Println("  /exit             Quit")
	fmt.Println("\n\033[1mVoice\033[0m")
	if voiceOn {
		fmt.Println("  F1/Space/Enter on empty prompt: start recording")
		fmt.Println("  Enter: transcribe and send | F1/Space: transcribe to draft")
	} else {
		fmt.Println("  Off: set a voice provider and model in Settings")
	}
	fmt.Println("\n\033[1mInput\033[0m")
	fmt.Println("  Arrow keys: move cursor/history | Home/End: line boundaries | Tab: complete slash commands")
}
func printStatus(a *Agent) {
	b := a.contextBudget()
	chat := a.callChatTarget()
	shown := chat.Label
	if shown == "" {
		shown = a.Cfg.Model
	}
	fmt.Printf("\n\033[1mSession\033[0m\n  Model: %s | Side tasks: %s\n  Mode: %s | Autopilot: %v | Web: %v | Max steps: %d\n", shown, a.auxiliaryModel(auxReview), a.Cfg.Mode, a.Cfg.Autopilot, a.Cfg.Web, a.Cfg.MaxSteps)
	fmt.Printf("  Compaction: model %s | endpoint %s\n", a.compactionModel(), a.Client.BaseURL)
	fmt.Printf("  Context budget: used %d / %d (%.1f%%) · remaining %d (%.1f%%) · source %s\n", b.Used, b.Limit, b.UsedPct, b.Remaining, b.RemainingPct, b.Source)
	if b.Warn {
		fmt.Println("  Context warning: occupancy ≥70% — prefer terse tools and charter updates")
	}
	if u := a.Client.LastMainUsage; u.Available {
		actualPct := 0.0
		limit := b.Limit
		if limit <= 0 {
			limit = a.Cfg.ContextLimit
		}
		if limit > 0 {
			actualPct = 100 * float64(u.InputTokens) / float64(limit)
		}
		delta := int64(u.EstimatedBefore) - u.InputTokens
		fmt.Printf("  Last main request: input %d / %d (%.1f%% of configured limit) | output %d\n", u.InputTokens, limit, actualPct, u.OutputTokens)
		fmt.Printf("  Details: cached input %d | reasoning output %d\n", u.CachedTokens, u.ReasoningTokens)
		fmt.Printf("  Estimate at request: ~%d | delta vs measured input: %+d tokens\n", u.EstimatedBefore, delta)
	} else {
		fmt.Println("  Last main request: not measured yet (or provider supplied no usage)")
	}
	fmt.Printf("  Tokens billed/reported this process: input %d, output %d, total %d\n", a.Client.InputTokens, a.Client.OutputTokens, a.Client.InputTokens+a.Client.OutputTokens)
	c := a.ensureCharter()
	transcription := strings.TrimSpace(a.Cfg.VoiceModel)
	if transcription == "" {
		transcription = "off"
	}
	fmt.Printf("  Recent tail items: %d | Charter findings: %d | Transcription: %s\n\n", len(a.History), len(c.Findings), transcription)
}

func setAutopilot(a *Agent, arg string) {
	switch arg {
	case "on":
		a.Cfg.Autopilot = true
	case "off":
		a.Cfg.Autopilot = false
	case "toggle":
		a.Cfg.Autopilot = !a.Cfg.Autopilot
	case "":
	default:
		fmt.Println("Usage: /autopilot on|off")
		return
	}
	fmt.Printf("Autopilot: %v\n", a.Cfg.Autopilot)
}
