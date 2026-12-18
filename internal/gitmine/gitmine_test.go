package gitmine

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func TestExtractAndMergeKeys(t *testing.T) {
	got := ExtractKeys("feat(PAY-123): handle refunds PAY-140 and A2B_X-9, ignore pay-1 and A-1 and PAY-123")
	want := []string{"PAY-123", "PAY-140", "A2B_X-9"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractKeys = %v, want %v", got, want)
	}

	merged := MergeKeys([]string{"BILL-1", "PAY-2"}, []string{"PAY-2", "NOTIF-7"})
	if wantMerged := []string{"BILL-1", "PAY-2", "NOTIF-7"}; !reflect.DeepEqual(merged, wantMerged) {
		t.Fatalf("MergeKeys = %v, want %v", merged, wantMerged)
	}
}

func TestGitMining(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	run("init", "-b", "feat/PAY-321-checkout")
	file := filepath.Join(dir, "handler.go")
	src := "package handler\n\nfunc Pay() {}\n\nfunc Refund() {}\n"
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "handler.go")
	run("commit", "-m", "BILL-100 add initial Pay and Refund handlers")

	if got := BranchTickets(dir); !reflect.DeepEqual(got, []string{"PAY-321"}) {
		t.Errorf("BranchTickets = %v, want [PAY-321]", got)
	}
	if got := LineTickets(dir, "handler.go", 3, 3); !reflect.DeepEqual(got, []string{"BILL-100"}) {
		t.Errorf("LineTickets = %v, want [BILL-100]", got)
	}
	if got := RangeTickets(dir, "", "HEAD"); !reflect.DeepEqual(got, []string{"BILL-100"}) {
		t.Errorf("RangeTickets = %v, want [BILL-100]", got)
	}
}
