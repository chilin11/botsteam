package store

import "testing"

func TestChatPullRequestUsesTheBranchTheChatWasTurnedInto(t *testing.T) {
	s, b, _ := executionFixture(t)
	ctx := t.Context()
	c, err := s.CreateConversation(ctx, b.ProjectID, "")
	execOK(t, err)
	put := func(id, action, state, branch string, at int) {
		t.Helper()
		_, err := s.db.Exec(`INSERT INTO execution_operations(id,project_id,conversation_id,binding_id,generation,action,state,expected_revision,lease_epoch,request_digest,manifest_json,result_json,created_at,updated_at,expires_at)
			VALUES(?,?,?,?,?,?,?,1,1,'d','{}',json_object('branch_name',?),?,?,0)`, id, b.ProjectID, c.ID, b.ID, b.Generation, action, state, branch, at, at)
		execOK(t, err)
	}
	put("old", "branch", "committed", "feature/old", 1)
	put("new", "branch", "committed", "feature/new", 2)
	put("rejected", "branch", "rejected", "feature/rejected", 3)
	put("merge", "merge", "committed", "feature/merge", 4)
	if url, branch, err := s.ChatPullRequest(ctx, b.ProjectID, c.ID, ""); err != nil || url != "" || branch != "feature/new" {
		t.Fatalf("url=%q branch=%q err=%v", url, branch, err)
	}
	for _, chat := range [][3]string{{b.ProjectID, "", ""}, {b.ProjectID, "", "bot_frontend"}, {"other", c.ID, ""}} {
		if url, branch, err := s.ChatPullRequest(ctx, chat[0], chat[1], chat[2]); err != nil || url+branch != "" {
			t.Errorf("%v: url=%q branch=%q err=%v", chat, url, branch, err)
		}
	}
	put("option", "branch", "committed", "--repo=x/y", 5) // never becomes a gh option
	if _, branch, _ := s.ChatPullRequest(ctx, b.ProjectID, c.ID, ""); branch != "" {
		t.Errorf("branch=%q", branch)
	}
}
