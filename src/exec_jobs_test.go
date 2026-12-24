package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestExecMovesToBackgroundAndJobStatus(t *testing.T) {
	old := execForegroundGrace
	execForegroundGrace = 100 * time.Millisecond
	t.Cleanup(func() { execForegroundGrace = old })

	a := &Agent{Cfg: Config{WorkspaceRoot: t.TempDir()}}
	ctx := a.bindDirs(context.Background())
	got := executeTool(ctx, "exec", `{"command":"printf 'start\\n'; sleep 0.3; printf 'done\\n'","timeout_seconds":5,"interactive":false}`)
	if !strings.Contains(got, "background_job=job-1") || !strings.Contains(got, "state=running") {
		t.Fatalf("exec result: %s", got)
	}
	t.Cleanup(func() { a.jobStopTool(`{"job_id":"job-1"}`) })
	status := a.jobStatusTool(`{"job_id":"job-1","wait_seconds":2}`)
	if !strings.Contains(status, "state=exited") || !strings.Contains(status, "exit_code=0") {
		t.Fatalf("status: %s", status)
	}
	if !strings.Contains(status, "start") || !strings.Contains(status, "done") {
		t.Fatalf("background output missing: %s", status)
	}
	list := a.jobStatusTool(`{"job_id":"","wait_seconds":0}`)
	if !strings.Contains(list, "job-1") || !strings.Contains(list, "state=exited") {
		t.Fatalf("list: %s", list)
	}
}

func TestBackgroundExecTimesOut(t *testing.T) {
	old := execForegroundGrace
	execForegroundGrace = 50 * time.Millisecond
	t.Cleanup(func() { execForegroundGrace = old })

	a := &Agent{Cfg: Config{WorkspaceRoot: t.TempDir()}}
	ctx := a.bindDirs(context.Background())
	got := executeTool(ctx, "exec", `{"command":"sleep 5","timeout_seconds":1,"interactive":false}`)
	if !strings.Contains(got, "background_job=job-1") {
		t.Fatalf("exec result: %s", got)
	}
	t.Cleanup(func() { a.jobStopTool(`{"job_id":"job-1"}`) })
	status := a.jobStatusTool(`{"job_id":"job-1","wait_seconds":3}`)
	if !strings.Contains(status, "state=timed_out") || !strings.Contains(status, "timed out") {
		t.Fatalf("status: %s", status)
	}
}

func TestBackgroundExecCanBeStopped(t *testing.T) {
	old := execForegroundGrace
	execForegroundGrace = 50 * time.Millisecond
	t.Cleanup(func() { execForegroundGrace = old })

	a := &Agent{Cfg: Config{WorkspaceRoot: t.TempDir()}}
	ctx := a.bindDirs(context.Background())
	got := executeTool(ctx, "exec", `{"command":"sleep 30","timeout_seconds":10,"interactive":false}`)
	if !strings.Contains(got, "background_job=job-1") {
		t.Fatalf("exec result: %s", got)
	}
	stopped := a.jobStopTool(`{"job_id":"job-1"}`)
	if !strings.Contains(stopped, "state=exited") || strings.Contains(stopped, "state=running") {
		t.Fatalf("stopped: %s", stopped)
	}
	if unknown := a.jobStatusTool(`{"job_id":"nope","wait_seconds":0}`); !strings.Contains(unknown, "unknown job") {
		t.Fatalf("unknown job: %s", unknown)
	}
}

func TestBackgroundJobOutputRedactsSecrets(t *testing.T) {
	old := execForegroundGrace
	execForegroundGrace = 50 * time.Millisecond
	t.Cleanup(func() { execForegroundGrace = old })

	a := &Agent{Cfg: Config{WorkspaceRoot: t.TempDir()}}
	ctx := withExecSecrets(a.bindDirs(context.Background()), []string{"topsecret"})
	got := executeTool(ctx, "exec", `{"command":"printf topsecret; sleep 0.2","timeout_seconds":5,"interactive":false}`)
	if strings.Contains(got, "topsecret") {
		t.Fatalf("secret leaked in detach notice: %s", got)
	}
	t.Cleanup(func() { a.jobStopTool(`{"job_id":"job-1"}`) })
	status := a.jobStatusTool(`{"job_id":"job-1","wait_seconds":2}`)
	if strings.Contains(status, "topsecret") {
		t.Fatalf("secret leaked in job status: %s", status)
	}
}

func TestExecForegroundWithStore(t *testing.T) {
	a := &Agent{Cfg: Config{WorkspaceRoot: t.TempDir()}}
	ctx := a.bindDirs(context.Background())
	got := executeTool(ctx, "exec", `{"command":"printf ok","timeout_seconds":5,"interactive":false}`)
	if !strings.Contains(got, "exit_code=0") || !strings.Contains(got, "ok") {
		t.Fatalf("foreground: %s", got)
	}
	if list := a.jobStatusTool(`{"job_id":"","wait_seconds":0}`); !strings.Contains(list, "no background jobs") {
		t.Fatalf("unexpected jobs: %s", list)
	}
	_ = os.Getenv("PATH")
}

func TestBackgroundJobArmsAFinishWatch(t *testing.T) {
	old := execForegroundGrace
	execForegroundGrace = 50 * time.Millisecond
	t.Cleanup(func() { execForegroundGrace = old })

	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, WorkspaceRoot: ws.Root, WatchesLive: true}}
	t.Cleanup(func() { stopThreadWatches(ws.ID, th.ID) })
	ctx := a.bindDirs(context.Background())
	got := executeTool(ctx, "exec", `{"command":"printf 'started\n'; sleep 0.4; printf 'done\n'","timeout_seconds":7200,"interactive":false}`)
	if !strings.Contains(got, "background_job=job-1") || !strings.Contains(got, "timeout=2h0m0s") {
		t.Fatalf("exec result: %s", got)
	}
	if !strings.Contains(got, "do not poll job_status") {
		t.Fatalf("notice still pushes polling: %s", got)
	}
	if list := a.listWatchesTool(""); !strings.Contains(list, "job job-1") {
		t.Fatalf("job watch not listed: %s", list)
	}
	vol := a.volatileInstructions()
	if !strings.Contains(vol, "job-1 running") || !strings.Contains(vol, "watch=watch-") || !strings.Contains(vol, "timeout=2h0m0s") {
		t.Fatalf("running job missing from context: %q", vol)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		items, _ := peekThreadMessages(ws.ID, th.ID)
		for _, item := range items {
			if strings.Contains(item.Text, "Background job job-1 finished") && strings.Contains(item.Text, "done") {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("job finish wake did not arrive")
}

func TestParallelJobFinishWakesAreBundled(t *testing.T) {
	old := execForegroundGrace
	execForegroundGrace = 50 * time.Millisecond
	t.Cleanup(func() { execForegroundGrace = old })

	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, WorkspaceRoot: ws.Root, WatchesLive: true}}
	t.Cleanup(func() { stopThreadWatches(ws.ID, th.ID) })
	ctx := a.bindDirs(context.Background())
	for _, cmd := range []string{`printf one; sleep 0.25`, `printf two; sleep 0.25`} {
		got := executeTool(ctx, "exec", `{"command":"`+cmd+`","timeout_seconds":5,"interactive":false}`)
		if !strings.Contains(got, "background_job=job-") {
			t.Fatalf("exec result: %s", got)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		items, _ := peekThreadMessages(ws.ID, th.ID)
		if len(items) == 0 {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if len(items) != 1 {
			t.Fatalf("parallel job wakes were not bundled: %d items: %+v", len(items), items)
		}
		text := items[0].Text
		if strings.Contains(text, "job-1") && strings.Contains(text, "job-2") && strings.Contains(text, "one") && strings.Contains(text, "two") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("bundled job finish wake did not arrive")
}
