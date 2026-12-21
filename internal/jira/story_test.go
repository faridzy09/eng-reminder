package jira

import "testing"

func TestIsQASubtaskType(t *testing.T) {
	for _, name := range []string{"Sub-task QA", "subtask QA", "Subtask-QA", "sub-task QA", "SUBTASK QA", "Sub-Task-QA"} {
		if !isQASubtaskType(name) {
			t.Errorf("isQASubtaskType(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"Sub-task Engineer", "Sub-task", "QA", "Subtask QA Review", ""} {
		if isQASubtaskType(name) {
			t.Errorf("isQASubtaskType(%q) = true, want false", name)
		}
	}
}

func TestClassifyStory(t *testing.T) {
	f := StoryFilter{
		ReadyStatus:  "Ready to Test",
		DoneStatus:   "Done",
		SkipStatuses: []string{"Ready to Test", "In Testing"},
	}
	eng := func(done bool) subtaskState { return subtaskState{engineer: true, done: done} }
	qa := func(done bool) subtaskState { return subtaskState{qa: true, done: done} }
	other := func(done bool) subtaskState { return subtaskState{done: done} }

	tests := []struct {
		name       string
		status     string
		subs       []subtaskState
		wantMove   bool
		wantTarget string
	}{
		{"ready to test, QA done → Done", "Ready to Test", []subtaskState{eng(true), qa(true)}, true, "Done"},
		{"ready to test, no QA sub-task → stay", "Ready to Test", []subtaskState{eng(true), other(true)}, false, ""},
		{"ready to test, QA not done → stay", "Ready to Test", []subtaskState{eng(true), qa(false)}, false, ""},
		{"ready to test, one of two QA not done → stay", "Ready to Test", []subtaskState{eng(true), qa(true), qa(false)}, false, ""},
		{"in progress, all done with QA → Done", "In Progress", []subtaskState{eng(true), qa(true)}, true, "Done"},
		{"in progress, all done without QA → Ready to Test", "In Progress", []subtaskState{eng(true), other(true)}, true, "Ready to Test"},
		{"in progress, engineers done, QA open → Ready to Test", "In Progress", []subtaskState{eng(true), qa(false)}, true, "Ready to Test"},
		{"in testing, no QA sub-task → stay", "In Testing", []subtaskState{eng(true)}, false, ""},
		{"engineer not done → stay", "In Progress", []subtaskState{eng(false), qa(true)}, false, ""},
		{"no sub-tasks → stay", "In Progress", nil, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cand, ok := classifyStory(tt.status, tt.subs, f)
			if ok != tt.wantMove {
				t.Fatalf("move = %v, want %v (target %q)", ok, tt.wantMove, cand.Target)
			}
			if ok && cand.Target != tt.wantTarget {
				t.Errorf("target = %q, want %q", cand.Target, tt.wantTarget)
			}
		})
	}
}
