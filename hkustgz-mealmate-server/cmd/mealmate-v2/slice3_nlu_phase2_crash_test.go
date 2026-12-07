//go:build darwin || linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

const (
	pendingCrashScenarioEnv = "MEALMATE_TEST_PENDING_CRASH_SCENARIO"
	pendingCrashDirEnv      = "MEALMATE_TEST_PENDING_CRASH_DIR"
	pendingCrashTestName    = "^TestSlice3Phase2PendingSurvivesProcessCrash$"
)

type pendingCrashCheckpoint struct {
	Conversation string
	Run          string
	Observation  string
}

func TestSlice3Phase2PendingSurvivesProcessCrash(t *testing.T) {
	if scenario := os.Getenv(pendingCrashScenarioEnv); scenario != "" {
		pendingCrashProcess(t, scenario, os.Getenv(pendingCrashDirEnv))
		return
	}

	for _, scenario := range []string{"accepted_hard_clause", "uncommitted_release", "committed_release"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			createBootstrapCatalog(t, filepath.Join(dir, "catalog.sqlite"), slice3Menu)
			checkpoint := killPendingCrashProcess(t, scenario, dir)
			f := openPendingCrashFixture(t, dir)

			path := "/api/v2/runs/" + checkpoint.Run
			old := catalogIntegrationJSON(t, f.server, http.MethodGet, path, "", http.StatusOK)
			stream := string(catalogIntegrationRequest(t, f.server, http.MethodGet, path+"/events", "", http.StatusOK))
			if scenario == "committed_release" {
				if old["status"] != "completed" || old["recommendation_result"] == nil || !strings.Contains(stream, "event: result\n") {
					t.Fatalf("a committed release must retain its terminal result after startup recovery: state=%v events=%s", old, stream)
				}
			} else if old["status"] != "failed" || old["error_code"] != "server_interrupted" || old["recommendation_result"] != nil ||
				strings.Contains(stream, "event: result\n") || !strings.Contains(stream, "event: done\n") {
				t.Fatalf("the killed Run must recover as interrupted without publishing: state=%v events=%s", old, stream)
			}
			if checkpoint.Observation != "" {
				var persisted bool
				err := f.service.runtimeDB.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT 1
FROM v2_catalog_observation WHERE run_id=? AND id=?)`, checkpoint.Run, checkpoint.Observation).Scan(&persisted)
				if err != nil || !persisted {
					t.Fatalf("the release actually ran before the kill: observation=%s persisted=%v err=%v", checkpoint.Observation, persisted, err)
				}
			}

			continued := f.start(t, checkpoint.Conversation, "after-process-crash", "按原来的条件继续推荐一道。")
			continued.rawCatalog = true
			args := remediationSearch(remediationIntent{Kind: "recommend", Seq: 1}, map[string]string{"q": "鸡肉盖饭"})
			got := continued.tool("search_dishes", slice3Encode(t, args))
			if scenario == "committed_release" {
				requireSlice3Receipt(t, "a committed release stays released in a new Run", got, "ok", "")
				ref := slice3Dish("r1", "f4")
				requireSlice3DishResult(t, continued.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1300)
				return
			}

			requireSlice3Receipt(t, "the accepted exclusion must still block new recommendations after SIGKILL", got, "not_executed", "ingredients_unverified")
			continued.assertNoPublication()
			clarified := continued.publish(slice3Encode(t, preferenceDialogue("ingredients_unverified", "zh-CN", 1)))
			if clarified.Kind != "clarify" || len(clarified.Items) != 0 || len(clarified.Alternatives) != 0 {
				t.Fatalf("the recovered exclusion must lead to a clarification without recommendations: %+v", clarified)
			}
		})
	}
}

func openPendingCrashFixture(t *testing.T, dir string) *slice3Fixture {
	t.Helper()
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	menu := filepath.Join(dir, "catalog.sqlite")
	args := appendCatalogArgs([]string{"-catalog-agent", "-db", filepath.Join(dir, "runtime.sqlite"),
		"-listen", "127.0.0.1:0", "-provider", "http://127.0.0.1:1/v1"}, menu, bootstrapSHA(t, menu))
	provider := &catalogTestModel{requests: make(chan catalogModelRequest, 8)}
	service, err := openDevelopmentService(t.Context(), args, func(string, string) model.Model { return provider })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(service.server.Handler)
	server.Client().Timeout = 5 * time.Second
	t.Cleanup(server.Close)
	return &slice3Fixture{service: service, server: server, provider: provider}
}

func pendingCrashProcess(t *testing.T, scenario, dir string) {
	t.Helper()
	f := openPendingCrashFixture(t, dir)
	conversation := f.conversation(t)
	blocked := f.start(t, conversation, "hard-condition", "不要猪肉，推荐一道正餐。")
	blocked.rawCatalog = true
	intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{{"exclude_ingredient", "猪肉", "hard", "不要猪肉"}}}
	got := blocked.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "the worker accepted the hard clause and returned a blocking diagnostic", got, "not_executed", "ingredients_unverified")
	blocked.assertNoPublication()

	checkpoint := pendingCrashCheckpoint{Conversation: conversation, Run: blocked.id}
	wantStatus := "running"
	if scenario != "accepted_hard_clause" {
		published := blocked.publish(slice3Encode(t, preferenceDialogue("ingredients_unverified", "zh-CN", 1)))
		if published.Kind != "clarify" || len(published.Items) != 0 {
			t.Fatalf("the seed must publish a clarification with no dishes: %+v", published)
		}
		const quote = "取消不吃猪肉这个限制"
		release := f.start(t, conversation, "release", quote+"，推荐鸡肉盖饭。")
		release.rawCatalog = true
		intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{{"release", "exclude_ingredient:猪肉", "hard", quote}}}
		got := release.tool("search_dishes", slice3Encode(t, remediationSearch(intent, map[string]string{"q": "鸡肉盖饭"})))
		requireSlice3Receipt(t, "a correctly sourced release has a usable search Observation", got, "ok", "")
		checkpoint.Run, checkpoint.Observation = release.id, got.ID
		if scenario == "committed_release" {
			ref := slice3Dish("r1", "f4")
			requireSlice3DishResult(t, release.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1300)
			wantStatus = "completed"
		} else {
			release.assertNoPublication()
		}
	}
	state := catalogIntegrationJSON(t, f.server, http.MethodGet, "/api/v2/runs/"+checkpoint.Run, "", http.StatusOK)
	if state["status"] != wantStatus {
		t.Fatalf("unexpected Run state at the crash barrier: %v", state)
	}
	ready := os.NewFile(3, "pending-crash-ready") // Dedicated pipe inherited from the parent test.
	if err := json.NewEncoder(ready).Encode(checkpoint); err != nil {
		t.Fatal(err)
	}
	if err := ready.Close(); err != nil {
		t.Fatal(err)
	}
	// Keep the process alive without sending a finish, cancellation or shutdown.
	select {}
}

func killPendingCrashProcess(t *testing.T, scenario, dir string) pendingCrashCheckpoint {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	var output bytes.Buffer
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, executable, "-test.run="+pendingCrashTestName)
	cmd.Env = []string{pendingCrashScenarioEnv + "=" + scenario, pendingCrashDirEnv + "=" + dir, "TMPDIR=" + dir}
	cmd.ExtraFiles = []*os.File{writer}
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = writer.Close()
	var checkpoint pendingCrashCheckpoint
	if err := json.NewDecoder(reader).Decode(&checkpoint); err != nil {
		cancel()
		waitErr := cmd.Wait()
		t.Fatalf("child did not reach the crash barrier: decode=%v exit=%v output=%s", err, waitErr, &output)
	}
	killErr := cmd.Process.Kill()
	waitErr := cmd.Wait()
	status, signaled := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if killErr != nil || waitErr == nil || !signaled || !status.Signaled() || status.Signal() != syscall.SIGKILL ||
		checkpoint.Conversation == "" || checkpoint.Run == "" {
		t.Fatalf("expected a confirmed SIGKILL after the crash barrier: kill=%v exit=%v checkpoint=%+v output=%s",
			killErr, waitErr, checkpoint, &output)
	}
	return checkpoint
}
