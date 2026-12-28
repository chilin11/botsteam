package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.json.JSONObject;
import org.junit.Test;

public final class PullRequestInfoTest {
    private static PullRequestInfo parse(String json) { return PullRequestInfo.parse(ChatState.json(json)); }

    @Test public void readsThePullRequestAndItsChecks() {
        PullRequestInfo info = parse("{\"found\":true,\"pull_request\":{\"number\":12,\"title\":\"Fix\",\"url\":\"https://github.com/a/b/pull/12\",\"state\":\"OPEN\",\"isDraft\":true,\"reviewDecision\":\"CHANGES_REQUESTED\","
                + "\"mergeable\":\"CONFLICTING\",\"headRefName\":\"fix\",\"baseRefName\":\"main\",\"checks\":[{\"name\":\"test\",\"workflow\":\"CI\",\"bucket\":\"fail\",\"link\":\"https://ci.example/1\"},"
                + "{\"name\":\"lint\",\"workflow\":\"lint\",\"bucket\":\"pass\",\"link\":\"http://plain.example\"},{\"name\":\"e2e\",\"bucket\":\"cancel\"},{\"name\":\"docs\",\"bucket\":\"pending\"},{\"name\":\"opt\",\"bucket\":\"skipping\"}]}}");
        assertTrue(info.found()); assertEquals(12, info.number); assertEquals("https://github.com/a/b/pull/12", info.url);
        assertEquals("Draft · fix → main · Changes requested · Has conflicts", info.facts(false)); assertEquals("草稿 · fix → main · 要求修改 · 有冲突", info.facts(true));
        assertEquals("CI / test", info.checks.get(0).name); assertTrue(info.checks.get(0).failed()); assertEquals("lint", info.checks.get(1).name); assertEquals("only https is offered", "", info.checks.get(1).link);
        assertEquals("2 failed · 1 running · 1 passed · 1 skipped", info.summary(false)); assertEquals("2 项未通过 · 1 项进行中 · 1 项通过 · 1 项跳过", info.summary(true));
    }
    @Test public void aMergedOneHasNoConflicts() {
        PullRequestInfo info = parse("{\"found\":true,\"pull_request\":{\"number\":1,\"state\":\"MERGED\",\"mergeable\":\"CONFLICTING\",\"headRefName\":\"a\",\"baseRefName\":\"b\",\"checks\":null}}");
        assertEquals("Merged · a → b", info.facts(false)); assertEquals("No checks yet.", info.summary(false));
    }
    @Test public void explainsWhyThereIsNone() {
        for (String reason : new String[]{"gh_missing", "gh_login", "not_github", "no_pull_request", "not_git_repository", "remote_project", "lookup_failed", "unsupported"}) {
            PullRequestInfo info = parse("{\"found\":false,\"reason\":\"" + reason + "\",\"detail\":\"d\"}"); assertFalse(info.found()); assertEquals("d", info.detail);
            for (boolean zh : new boolean[]{true, false}) { String text = PullRequestInfo.reasonText(reason, zh); assertFalse(text.isEmpty()); assertEquals(reason, reason.equals("lookup_failed"), text.equals(PullRequestInfo.reasonText("new_reason", zh))); }
        }
        assertEquals("lookup_failed", parse("{}").reason); assertEquals("lookup_failed", parse("{\"found\":true}").reason);
    }
    @Test public void linksMustBeHttps() {
        assertEquals("", PullRequestInfo.link("javascript:alert(1)")); assertEquals("", PullRequestInfo.link("https://a b")); assertEquals("https://a/b", PullRequestInfo.link("https://a/b"));
    }
    @Test public void asksForOneChatAndNeverForLogs() {
        assertEquals("/api/pull-request?project_id=p&conversation_id=c+1", PullRequestInfo.query("p", "c 1", "b", false));
        assertEquals("/api/pull-request?project_id=p&employee_id=b", PullRequestInfo.query("p", "", "b", true));
        assertEquals("/api/pull-request?project_id=p", PullRequestInfo.query("p", "", "b", false));
        assertFalse(PullRequestInfo.query("p", "c", "b", false).contains("logs"));
    }
    @Test public void anEndedSignInIsNotAFailedLookup() {
        assertNull(PullRequestInfo.failed(new ApiClient.Failure(401, "x"))); assertEquals("unsupported", PullRequestInfo.failed(new ApiClient.Failure(404, "x")).reason);
        assertEquals("lookup_failed", PullRequestInfo.failed(new ApiClient.Failure(500, "x")).reason); assertEquals("lookup_failed", PullRequestInfo.failed(new java.io.IOException()).reason);
    }
}
