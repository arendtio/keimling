package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// auxiliary_model is shared by approval review, output filtering, and
// autopilot supervision. Delegate profiles use the active chat model; web
// search uses its own service. Automatic thread titles still accept the legacy
// --delegate-fast-model flag.
//
// Decision model is a normal purpose selector: any configured model can be
// chosen. The approval review uses: review flag, decision_model,
// auxiliary_model, then the chat model of the run or thread.
//
// Review fallback, output filtering, and autopilot use: task flag,
// auxiliary_model, then the chat model of the run or thread. Thread titles use
// the legacy --delegate-fast-model flag, then the chat model.
//
// Every task passes its own marker; auxiliarySetting centralizes its setting.
//
// A saved auxiliary model that no configured provider offers is ignored: the
// task falls back to the chat model and says so once.

// auxiliaryTask names one side task. The marker keeps the "which model does
// this task read" decision out of the call sites.
type auxiliaryTask int

const (
	auxReview auxiliaryTask = iota
	auxFilter
	auxPilot
	auxThreadTitle
	auxSpeechScript
)

// auxiliarySetting maps a task to its own flag and saved model. Review, filter,
// autopilot, and the speech script rewrite share auxiliary_model; thread titles
// use only the legacy flag.
func (c Config) auxiliarySetting(task auxiliaryTask) (flagValue, saved string) {
	switch task {
	case auxReview:
		return c.ReviewModel, c.DecisionModel
	case auxPilot:
		return c.PilotModel, c.AuxiliaryModel
	case auxFilter:
		return "", c.AuxiliaryModel
	case auxThreadTitle:
		return c.DelegateFast, ""
	case auxSpeechScript:
		return "", c.AuxiliaryModel
	default:
		return "", ""
	}
}

// auxiliaryModel resolves one auxiliary task. Task-specific flags are applied
// before the shared setting; otherwise it falls back to the chat model.
// Thread titles retain the legacy --delegate-fast-model override.
//
// A saved model that no configured provider offers is ignored: the task falls
// back to the chat model and says so once.
func (a *Agent) auxiliaryModel(task auxiliaryTask) string {
	if a == nil {
		return ""
	}
	flagValue, configured := a.Cfg.auxiliarySetting(task)
	if m := strings.TrimSpace(flagValue); m != "" {
		return m
	}
	configured = strings.TrimSpace(configured)
	if configured == "" {
		if task == auxReview {
			return a.auxiliaryModel(auxFilter)
		}
		return a.auxiliaryChatModel()
	}
	if !auxiliaryModelSaved(a.Cfg.ConfigPath, configured) {
		fallback := a.auxiliaryChatModel()
		if task == auxReview {
			fallback = a.auxiliaryModel(auxFilter)
		}
		a.noteAuxiliaryFallback(configured, fallback)
		return fallback
	}
	return configured
}

// auxiliaryChatModel is the normal chat model: the one frozen for the run in
// progress, else the Settings chat model.
func (a *Agent) auxiliaryChatModel() string {
	if a == nil {
		return ""
	}
	if a.runChat != nil {
		if m := strings.TrimSpace(a.runChat.Model); m != "" {
			return m
		}
	}
	return strings.TrimSpace(a.Cfg.Model)
}

// auxiliaryModelSaved reports whether a configured provider offers the model.
// Without saved providers there is nothing to compare, so the value stands.
func auxiliaryModelSaved(configPath, model string) bool {
	configPath = strings.TrimSpace(configPath)
	model = strings.TrimSpace(model)
	if configPath == "" || model == "" {
		return true
	}
	fc, err := readConfiguration(configPath)
	if err != nil || len(fc.ModelProviders) == 0 {
		return true
	}
	fc.ensureModelProviders()
	p, m := findProviderModel(fc.ModelProviders, model, fc.ActiveModelProviderID)
	return p != nil && m != nil
}

// auxiliaryWarned keeps the fallback notice to one line per model and process.
var auxiliaryWarned sync.Map

func (a *Agent) noteAuxiliaryFallback(configured, fallback string) {
	key := strings.TrimSpace(a.Cfg.ConfigPath) + "\x00" + configured
	if _, seen := auxiliaryWarned.LoadOrStore(key, true); seen {
		return
	}
	if fallback == "" {
		fallback = "the chat model"
	}
	a.println(fmt.Sprintf("\u25cc Auxiliary model %q is not a saved provider model; using %q for side tasks. Change it in Settings.", configured, fallback))
}

// approvalReview is the automatic approval review on the side-task model, or
// on the purpose-decision model when one is saved.
func (a *Agent) approvalReview(ctx context.Context, tool, args, cwd, purpose, trigger string, sus *SoftSuspicion) (Verdict, error) {
	since := time.Now()
	defer a.addTurn(timeReview, since)
	model := a.auxiliaryModel(auxReview)
	prefer := ""
	if dm := strings.TrimSpace(a.Cfg.DecisionModel); dm != "" && model == dm {
		prefer = a.Cfg.DecisionProviderID
	}
	return a.sideClientFor(model, prefer).Review(ctx, model, a.Cfg.ApprovalPolicy, tool, args, cwd, purpose, trigger, sus, a.Cfg.ApprovalPolicyReplace)
}

// pilotReview is one autopilot supervision call on the side-task model.
// The worker keeps the same instruction and history it always had.
func (a *Agent) pilotReview(ctx context.Context, message, report string) (PilotDecision, error) {
	since := time.Now()
	defer a.addTurn(timeAutopilot, since)
	model := a.auxiliaryModel(auxPilot)
	return a.sideClient(model).Pilot(ctx, model, a.Cfg.PilotReasoning, message, report, a.autopilotPrompt(), a.modelInput())
}
