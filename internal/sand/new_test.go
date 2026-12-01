package sand

import "testing"

// The branch name is the handoff between `new` and `up`: one writes it, the other reads the
// ticket key back out. It was `guy/` in both, compiled in, which is the one thing in here
// that made the tool refuse to work for anybody else.
func TestTicketBranchRoundTripsUnderAnyPrefix(t *testing.T) {
	tk, err := ParseTicket("PLAT-1532", "Instance dormancy: don't leak the fd!", "", "paste")
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"kim", "guy", "kim/wip", "/kim/"} {
		branch := ticketBranch(prefix, tk)
		want := branchPrefix(prefix) + "PLAT-1532-instance-dormancy-don-t-leak-the-fd"
		if branch != want {
			t.Errorf("ticketBranch(%q) = %q, want %q", prefix, branch, want)
		}
		if key, ok := ticketFromBranch(prefix, branch); !ok || key != "PLAT-1532" {
			t.Errorf("ticketFromBranch(%q, %q) = %q, %v", prefix, branch, key, ok)
		}
	}
	// Someone else's branch is not this machine's ticket.
	if _, ok := ticketFromBranch("kim", "guy/PLAT-1532-instance-dormancy"); ok {
		t.Error("read a ticket out of another prefix's branch")
	}
	for _, branch := range []string{"kim/main", "kim/PLAT-1532", "kim/plat-1532-lower", "kim/1532-issue"} {
		if _, ok := ticketFromBranch("kim", branch); ok {
			t.Errorf("%q read as a ticket branch", branch)
		}
	}
	// A hand-made GitHub issue branch still reads as one.
	if n, ok := issueNumberFromBranch("kim", "kim/1532-instance-dormancy"); !ok || n != 1532 {
		t.Errorf("issueNumberFromBranch = %d, %v", n, ok)
	}
}

// Unset is not a name: guessing $USER made one Mac's branches `guygrigsby/...` while the
// branches were actually `guy/...`, and `up` could no longer read its own handoff.
func TestBranchPrefixIsRequired(t *testing.T) {
	configHome(t)
	t.Setenv("USER", "kim")
	t.Setenv("LOGNAME", "kim")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.BranchPrefix != "" {
		t.Errorf("branch_prefix = %q, want no default", c.BranchPrefix)
	}
	if v, err := Get("branch_prefix"); err != nil || v != "" {
		t.Fatalf("get branch_prefix = %q, %v; want empty", v, err)
	}
	if _, err := Set([][2]string{{"branch_prefix", "kim/sand"}}); err != nil {
		t.Fatal(err)
	}
	if v, err := Get("branch_prefix"); err != nil || v != "kim/sand" {
		t.Fatalf("get branch_prefix = %q, %v", v, err)
	}
}
