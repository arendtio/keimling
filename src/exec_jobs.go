package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// execForegroundGrace is how long a non-interactive exec may block its tool
// call before it moves to the background. Tests shorten it.
var execForegroundGrace = 30 * time.Second

type execJobsKey struct{}
type execSecretsKey struct{}

func withExecJobs(ctx context.Context, store *execJobStore) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, execJobsKey{}, store)
}

func execJobsFrom(ctx context.Context) *execJobStore {
	if ctx == nil {
		return nil
	}
	store, _ := ctx.Value(execJobsKey{}).(*execJobStore)
	return store
}

func withExecSecrets(ctx context.Context, secrets []string) context.Context {
	if len(secrets) == 0 {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, execSecretsKey{}, append([]string(nil), secrets...))
}

func execSecretsFrom(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	secrets, _ := ctx.Value(execSecretsKey{}).([]string)
	if len(secrets) == 0 {
		return nil
	}
	return append([]string(nil), secrets...)
}

type execJobStore struct {
	mu    sync.Mutex
	seq   int
	jobs  map[string]*execJob
	ids   []string
	agent *Agent
}

type execJob struct {
	ID      string
	watchID string
	// unitKey is the unit (chat thread or agent instance) that started the job,
	// fixed when the job starts so its activity state follows the job even after
	// the run that started it ends.
	unitKey  string
	Command  string
	Dir      string
	Started  time.Time
	Timeout  time.Duration
	pgid     int
	output   *execSink
	secrets  []string
	done     chan struct{}
	running  bool
	timedOut bool
	exitCode int
	errText  string
	finished time.Time
	store    *execJobStore
}

func (a *Agent) jobStore() *execJobStore {
	if a == nil {
		return nil
	}
	a.jobsOnce.Do(func() {
		a.execJobs = &execJobStore{jobs: map[string]*execJob{}, agent: a}
	})
	return a.execJobs
}

func (s *execJobStore) add(pgid int, command, dir string, started time.Time, timeout time.Duration, output *execSink, secrets []string) *execJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	id := fmt.Sprintf("job-%d", s.seq)
	job := &execJob{
		ID:      id,
		unitKey: unitActivityKeyForAgent(s.agent),
		Command: command,
		Dir:     dir,
		Started: started,
		Timeout: timeout,
		pgid:    pgid,
		output:  output,
		secrets: secrets,
		done:    make(chan struct{}),
		running: true,
		store:   s,
	}
	s.jobs[id] = job
	s.ids = append(s.ids, id)
	// The unit's activity state counts a running background job as active, even
	// after the turn that started it has ended.
	noteUnitJobRunning(job.unitKey, job, true)
	return job
}

func (s *execJobStore) supervise(job *execJob, done <-chan error, remaining time.Duration) {
	if remaining < 0 {
		remaining = 0
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	var err error
	timedOut := false
	select {
	case err = <-done:
	case <-timer.C:
		timedOut = true
		killProcessGroup(job.pgid)
		err = <-done
	}
	releaseCommandGroup(job.pgid)
	exit, errText := execExitResult(err)
	s.mu.Lock()
	job.running = false
	job.timedOut = timedOut
	job.exitCode = exit
	job.errText = errText
	job.finished = time.Now()
	// A finished job no longer makes its unit active; clear it before done is
	// closed so a waiter sees the state settled.
	noteUnitJobRunning(job.unitKey, job, false)
	close(job.done)
	s.mu.Unlock()
}

func execExitResult(err error) (int, string) {
	if err == nil {
		return 0, ""
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), ""
	}
	return -1, err.Error()
}

func backgroundJobNotice(job *execJob, watchID string) string {
	line := "The command is still running after " + execForegroundGrace.String() + " and continues in the background. Do not repeat it. "
	if watchID != "" {
		line += "Watch " + watchID + " is armed and wakes you when the job finishes; do not poll job_status, end the turn and wait for the wake. Use job_status only for an on-demand check or job_stop to cancel.\n"
	} else {
		line += "Call job_status with job_id=\"" + job.ID + "\" (wait_seconds 0-30) to inspect status/output, or job_stop to cancel.\n"
	}
	return "background_job=" + job.ID + "\n" + line + formatJobStatus(job, true)
}

// armJobWatch creates the one-shot watch that wakes this chat or agent when the
// job finishes. It returns the watch id, or empty when this host has no wake
// loop to deliver it.
func (s *execJobStore) armJobWatch(job *execJob) string {
	if s == nil || s.agent == nil || job == nil {
		return ""
	}
	a := s.agent
	place, ok := a.watchPlace()
	if !ok {
		return ""
	}
	if place.threadPlace() && !a.Cfg.WatchesLive {
		return ""
	}
	w := AgentWatch{
		ID:      newStampedID("watch"),
		Kind:    "job",
		JobID:   job.ID,
		Message: "Background job " + job.ID + " finished.",
	}
	if err := addAgentWatch(place.path, w); err != nil {
		return ""
	}
	s.mu.Lock()
	job.watchID = w.ID
	s.mu.Unlock()
	a.ensureLiveWatchesAt(place)
	return w.ID
}

// runningNotice lists the jobs still running, for the context of the next
// request. The finish watch is named so the model need not rediscover it.
func (s *execJobStore) runningNotice() string {
	if s == nil {
		return ""
	}
	type entry struct {
		id, watch, command string
		secrets            []string
		elapsed, timeout   time.Duration
	}
	s.mu.Lock()
	var rows []entry
	for _, id := range s.ids {
		job := s.jobs[id]
		if job == nil || !job.running {
			continue
		}
		rows = append(rows, entry{
			id: id, watch: job.watchID, command: job.Command, secrets: job.secrets,
			elapsed: time.Since(job.Started), timeout: job.Timeout,
		})
	}
	s.mu.Unlock()
	if len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Background exec jobs still running (a finish watch wakes this chat when one ends):\n")
	for _, r := range rows {
		cmd := strings.Join(strings.Fields(redactAllSecrets(r.command, r.secrets)), " ")
		cmd = clipText(cmd, 160)
		fmt.Fprintf(&b, "- %s running elapsed=%s timeout=%s", r.id, r.elapsed.Round(time.Second), r.timeout)
		if r.watch != "" {
			fmt.Fprintf(&b, " watch=%s", r.watch)
		}
		fmt.Fprintf(&b, " command=%s\n", cmd)
	}
	return strings.TrimSpace(b.String())
}

func (a *Agent) runningJobsNotice() string {
	if a == nil {
		return ""
	}
	return a.jobStore().runningNotice()
}

func (s *execJobStore) status(jobID string, wait time.Duration) string {
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return s.list()
	}
	s.mu.Lock()
	job := s.jobs[jobID]
	s.mu.Unlock()
	if job == nil {
		return fmt.Sprintf("unknown job %q", jobID)
	}
	if wait > 30*time.Second {
		wait = 30 * time.Second
	}
	if wait > 0 {
		s.mu.Lock()
		running := job.running
		done := job.done
		s.mu.Unlock()
		if running {
			timer := time.NewTimer(wait)
			select {
			case <-done:
			case <-timer.C:
			}
			timer.Stop()
		}
	}
	return formatJobStatus(job, true)
}

func (s *execJobStore) list() string {
	s.mu.Lock()
	ids := append([]string(nil), s.ids...)
	s.mu.Unlock()
	if len(ids) == 0 {
		return "no background jobs"
	}
	var b strings.Builder
	for _, id := range ids {
		s.mu.Lock()
		job := s.jobs[id]
		if job == nil {
			s.mu.Unlock()
			continue
		}
		state := "running"
		if !job.running {
			switch {
			case job.timedOut:
				state = "timed_out"
			case job.errText != "":
				state = "error"
			default:
				state = "exited"
			}
		}
		exit := job.exitCode
		started := job.Started
		finished := job.finished
		command := job.Command
		e := job.errText
		secrets := job.secrets
		s.mu.Unlock()
		command = redactAllSecrets(command, secrets)
		e = redactAllSecrets(e, secrets)
		elapsed := time.Since(started)
		if !finished.IsZero() {
			elapsed = finished.Sub(started)
		}
		fmt.Fprintf(&b, "%s state=%s", id, state)
		if state != "running" && state != "timed_out" && state != "error" {
			fmt.Fprintf(&b, " exit_code=%d", exit)
		}
		if e != "" {
			fmt.Fprintf(&b, " error=%q", e)
		}
		fmt.Fprintf(&b, " elapsed=%s command=%s\n", elapsed.Round(time.Millisecond), command)
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatJobStatus(job *execJob, includeOutput bool) string {
	if job == nil || job.store == nil {
		return "unknown job"
	}
	s := job.store
	s.mu.Lock()
	running := job.running
	state := "running"
	if !running {
		switch {
		case job.timedOut:
			state = "timed_out"
		case job.errText != "":
			state = "error"
		default:
			state = "exited"
		}
	}
	exit := job.exitCode
	timedOut := job.timedOut
	started := job.Started
	finished := job.finished
	timeout := job.Timeout
	command := job.Command
	dir := job.Dir
	errText := job.errText
	secrets := job.secrets
	s.mu.Unlock()
	command = redactAllSecrets(command, secrets)
	errText = redactAllSecrets(errText, secrets)
	elapsed := time.Since(started)
	if !finished.IsZero() {
		elapsed = finished.Sub(started)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "job_id=%s state=%s\n", job.ID, state)
	fmt.Fprintf(&b, "command=%s\n", command)
	if dir != "" {
		fmt.Fprintf(&b, "dir=%s\n", dir)
	}
	fmt.Fprintf(&b, "elapsed=%s timeout=%s", elapsed.Round(time.Millisecond), timeout)
	if !finished.IsZero() {
		loc := time.Local
		if job.store != nil && job.store.agent != nil {
			loc = job.store.agent.Cfg.reportLocation()
		}
		fmt.Fprintf(&b, " finished=%s", finished.In(loc).Format(time.RFC3339))
	}
	b.WriteByte('\n')
	if !running {
		if timedOut {
			fmt.Fprintf(&b, "exit_code=%d (timed out after %s)\n", exit, timeout)
		} else {
			fmt.Fprintf(&b, "exit_code=%d\n", exit)
		}
		if errText != "" {
			fmt.Fprintf(&b, "error=%s\n", errText)
		}
	}
	if includeOutput {
		out := job.output.Snapshot()
		out = redactAllSecrets(out, secrets)
		if out == "" {
			b.WriteString("output: (empty)\n")
		} else {
			b.WriteString("output:\n")
			b.WriteString(out)
			if !strings.HasSuffix(out, "\n") {
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

func (a *Agent) jobStatusTool(args string) string {
	var x struct {
		JobID       string `json:"job_id"`
		WaitSeconds int    `json:"wait_seconds"`
	}
	if err := decodeArgs(args, &x); err != nil {
		return err.Error()
	}
	store := a.jobStore()
	if store == nil {
		return "no background jobs"
	}
	wait := time.Duration(x.WaitSeconds) * time.Second
	if wait < 0 {
		wait = 0
	}
	if wait > 30*time.Second {
		wait = 30 * time.Second
	}
	return store.status(x.JobID, wait)
}

func (a *Agent) jobStopTool(args string) string {
	var x struct {
		JobID string `json:"job_id"`
	}
	if err := decodeArgs(args, &x); err != nil {
		return err.Error()
	}
	id := strings.TrimSpace(x.JobID)
	if id == "" {
		return "job_id required"
	}
	store := a.jobStore()
	if store == nil {
		return "no background jobs"
	}
	store.mu.Lock()
	job := store.jobs[id]
	running := job != nil && job.running
	store.mu.Unlock()
	if job == nil {
		return fmt.Sprintf("unknown job %q", id)
	}
	if running {
		killProcessGroup(job.pgid)
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-job.done:
		case <-timer.C:
		}
		timer.Stop()
	}
	return formatJobStatus(job, true)
}

func jobToolDefs() []map[string]any {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	return []map[string]any{
		toolDef("job_status", "Inspect a background exec job started by the exec tool. A background job has a finish watch that wakes you when it ends, so use job_status only for an on-demand check instead of polling. Returns state (running/exited/timed_out/error), exit code, timing, and output. Pass an empty job_id to list jobs. wait_seconds 0 returns immediately; 1-30 waits briefly for a running job to finish.", map[string]any{
			"job_id":       str("Job id from the exec result, or empty to list jobs"),
			"wait_seconds": map[string]any{"type": "integer", "description": "0 for immediate, or 1-30 to wait for a running job to finish"},
		}, "job_id", "wait_seconds"),
		toolDef("job_stop", "Stop a background exec job and its process group.", map[string]any{
			"job_id": str("Job id from the exec result"),
		}, "job_id"),
	}
}
