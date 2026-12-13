package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestKubernetesRunsZenith runs the zenith image on a real cluster:
// clone a public repository, files and git through exec, zenith against
// a fake model on the test machine, diff and bundle, then cancel a second
// run and check its pod goes. It needs a throwaway cluster:
//
//	ZENITH_CONSOLE_TEST_KUBECONFIG=<path>        (never your usual kubeconfig)
//	ZENITH_CONSOLE_TEST_KUBE_HOST_IP=<ip>        (this machine, as pods reach it)
//	ZENITH_CONSOLE_TEST_IMAGE=ghcr.io/divmora/zenith:0.1.1 (loaded into the cluster)
func TestKubernetesRunsZenith(t *testing.T) {
	kubeconfig, hostIP := os.Getenv("ZENITH_CONSOLE_TEST_KUBECONFIG"), os.Getenv("ZENITH_CONSOLE_TEST_KUBE_HOST_IP")
	if kubeconfig == "" || hostIP == "" {
		t.Skip("set ZENITH_CONSOLE_TEST_KUBECONFIG and ZENITH_CONSOLE_TEST_KUBE_HOST_IP to run against a cluster")
	}
	image := os.Getenv("ZENITH_CONSOLE_TEST_IMAGE")
	if image == "" {
		image = "ghcr.io/divmora/zenith:0.1.1"
	}
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	hang := make(chan struct{})
	model := &fakeModel{}
	mux := http.NewServeMux()
	mux.Handle("/hang/", http.StripPrefix("/hang", &fakeModel{hang: hang}))
	mux.Handle("/", model)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { close(hang); _ = srv.Close() })

	k, err := NewKubernetes(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	k.Namespace, k.CPU, k.Memory, k.EphemeralStorage, k.MaxLifetime = "default", "1", "1g", "4Gi", 30*time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	job := Job{ID: fmt.Sprintf("kt-%d", time.Now().UnixNano()), Image: image, CloneURL: "https://github.com/octocat/Hello-World.git", BaseBranch: "master"}
	sb, err := k.Prepare(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sb.Close(context.Background()) }()

	if err := sb.WriteFile(ctx, "note.txt", []byte("outside the repo")); err != nil {
		t.Fatal(err)
	}
	if b, err := sb.ReadFile(ctx, "note.txt", 100); err != nil || string(b) != "outside the repo" {
		t.Errorf("ReadFile = %q, %v", b, err)
	}
	if out, err := sb.Git(ctx, "status", "--porcelain"); err != nil || out != "" {
		t.Errorf("git status = %q, %v", out, err)
	}
	args := []string{"run", "--events", "-", "--events-level", "full", "--result", "/tmp/r.json", "--timeout", "5m", "--task", "Add HELLO.md", "--model", "openai-compatible:fake"}
	env := map[string]string{"OPENAI_COMPATIBLE_BASE_URL": fmt.Sprintf("http://%s:%d/v1", hostIP, port), "OPENAI_COMPATIBLE_API_KEY": "kube-model-key-789"}
	var lines [][]byte
	code, logs, err := sb.Run(ctx, args, env, func(l []byte) { lines = append(lines, l) })
	if err != nil || code != 0 {
		t.Fatalf("run: %d %v\n%s", code, err, logs)
	}
	var res struct {
		Status, Branch, BaseSHA, CommitSHA string
	}
	for _, l := range lines {
		var e struct {
			Type   string          `json:"type"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(l, &e) == nil && e.Type == "task_finished" {
			var r struct {
				Status    string `json:"status"`
				Branch    string `json:"branch"`
				BaseSHA   string `json:"base_sha"`
				CommitSHA string `json:"commit_sha"`
			}
			_ = json.Unmarshal(e.Result, &r)
			res.Status, res.Branch, res.BaseSHA, res.CommitSHA = r.Status, r.Branch, r.BaseSHA, r.CommitSHA
		}
		if bytes.Contains(l, []byte("kube-model-key-789")) {
			t.Error("an event carries the model key")
		}
	}
	t.Logf("%d events, result %+v", len(lines), res)
	if res.Status != "done" || res.CommitSHA == "" {
		t.Fatalf("zenith did not finish: %+v\n%s", res, logs)
	}
	diff, _, err := sb.Diff(ctx, res.BaseSHA, res.CommitSHA, 1<<20)
	if err != nil || !strings.Contains(diff, "+hello from zenith-console") {
		t.Errorf("diff = %q, %v", diff, err)
	}
	if b, err := sb.Bundle(ctx, res.Branch, res.BaseSHA, 1<<20); err != nil || !bytes.HasPrefix(b, []byte("# v")) {
		t.Errorf("bundle: %v", err)
	}
	// The pod spec carries no secret.
	pod, err := k.Client.CoreV1().Pods("default").Get(ctx, podName(job.ID), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if spec, _ := json.Marshal(pod.Spec); bytes.Contains(spec, []byte("kube-model-key-789")) {
		t.Error("the pod spec carries the model key")
	}
	if err := sb.Close(ctx); err != nil {
		t.Fatal(err)
	}

	// Cancel: the run returns and its pod is deleted.
	job2 := Job{ID: job.ID + "-c", Image: image, CloneURL: job.CloneURL, BaseBranch: "master"}
	sb2, err := k.Prepare(ctx, job2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sb2.Close(context.Background()) }()
	rctx, rcancel := context.WithCancel(ctx)
	started := make(chan struct{}, 1)
	done := make(chan error, 1)
	env2 := map[string]string{"OPENAI_COMPATIBLE_BASE_URL": fmt.Sprintf("http://%s:%d/hang/v1", hostIP, port)}
	go func() {
		_, _, err := sb2.Run(rctx, []string{"run", "--events", "-", "--result", "/tmp/r.json", "--task", "x", "--model", "openai-compatible:fake"}, env2, func([]byte) {
			select {
			case started <- struct{}{}:
			default:
			}
		})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Minute):
		t.Fatal("zenith never started")
	}
	rcancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a cancelled run returned no error")
		}
	case <-time.After(2 * time.Minute):
		t.Fatal("Run did not return after cancel")
	}
	deadline := time.Now().Add(time.Minute)
	for {
		if _, err := k.Client.CoreV1().Pods("default").Get(ctx, podName(job2.ID), metav1.GetOptions{}); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the cancelled run's pod is still there")
		}
		time.Sleep(2 * time.Second)
	}
}
