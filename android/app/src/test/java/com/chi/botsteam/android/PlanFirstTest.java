package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

import static org.junit.Assert.*;

public final class PlanFirstTest {
    private static JSONObject draft(String state, int revision, String... actions) throws Exception {
        JSONArray tasks = new JSONArray()
                .put(new JSONObject().put("key", "api").put("title", "Write the API").put("assigned_employee_id", "e1"))
                .put(new JSONObject().put("key", "qa").put("title", "Test it").put("assigned_employee_id", "e2").put("read_only", true));
        return new JSONObject().put("root_task_id", "root").put("draft_id", "d" + revision).put("revision", revision).put("plan_digest", "sha")
                .put("state", state).put("plan", new JSONObject().put("summary", "Two steps").put("tasks", tasks))
                .put("allowed_actions", new JSONArray(java.util.Arrays.asList(actions)));
    }

    @Test public void awaitingRootsAreDecidedNotSteered() throws Exception {
        JSONObject task = new JSONObject().put("id", "root").put("project_id", "p").put("conversation_id", "c").put("status", "running")
                .put("phase", "awaiting_confirmation").put("assigned_employee_id", "lead").put("created_at", "2026-01-01T00:00:00Z");
        assertTrue(PlanFirst.awaiting(task));
        assertTrue(PlanFirst.awaiting(new JSONObject().put("status", "pending").put("plan_state", "awaiting_confirmation")));
        assertFalse(PlanFirst.awaiting(new JSONObject().put("status", "cancelled").put("phase", "awaiting_confirmation")));
        assertFalse(PlanFirst.awaiting(new JSONObject().put("status", "running").put("parent_id", "x").put("phase", "awaiting_confirmation")));
        ChatState chat = new ChatState("p", "c", new ChatState.ProjectData());
        chat.tasks(new JSONArray().put(task));
        assertNull(chat.steerRoot("c", "", false));
        task.put("phase", "running"); chat.tasks(new JSONArray().put(task));
        assertNotNull(chat.steerRoot("c", "", false));
    }

    @Test public void parsesOnlyThisRootsDraft() throws Exception {
        PlanFirst.Draft d = PlanFirst.parse("root", draft("awaiting_confirmation", 2, "approve", "revise", "cancel", "delete"));
        assertNotNull(d);
        assertEquals(2, d.revision); assertEquals("Two steps", d.summary); assertEquals(2, d.rows.size());
        assertTrue(d.rows.get(1).readOnly); assertEquals("api", d.firstKey());
        assertEquals(3, d.actions.size()); assertFalse(d.allows("delete"));
        assertNull(PlanFirst.parse("other", draft("awaiting_confirmation", 1)));
        assertNull(PlanFirst.parse("root", new JSONObject().put("root_task_id", "root")));
    }

    /** A draft the coordinator is still writing, as the server returns it: no digest and no plan yet. */
    private static JSONObject drafting(int revision) throws Exception {
        return new JSONObject().put("root_task_id", "root").put("draft_id", "d" + revision).put("revision", revision).put("plan_digest", "")
                .put("state", "drafting").put("allowed_actions", new JSONArray());
    }

    @Test public void draftingPlansParseWithoutADigest() throws Exception {
        PlanFirst.Draft d = PlanFirst.parse("root", drafting(2));
        assertNotNull("a draft still being written has no digest yet", d);
        assertEquals("drafting", d.state); assertEquals("", d.digest); assertEquals(2, d.revision);
        assertTrue(d.rows.isEmpty()); assertTrue(d.actions.isEmpty()); assertEquals("", d.summary);
        assertNotNull(PlanFirst.parse("root", drafting(1).put("plan_digest", JSONObject.NULL)));
        assertNotNull("a closed draft that never got a digest", PlanFirst.parse("root", drafting(1).put("state", "cancelled")));
        assertNull("a plan to confirm must carry its digest", PlanFirst.parse("root", draft("awaiting_confirmation", 1, "approve").put("plan_digest", "")));
        assertNull(PlanFirst.parse("root", draft("awaiting_confirmation", 1, "approve").put("plan_digest", JSONObject.NULL)));
    }

    @Test public void decisionsNeedADigestAndAPlanWaitingForConfirmation() throws Exception {
        PlanFirst.Draft writing = PlanFirst.parse("root", drafting(1).put("allowed_actions", new JSONArray().put("cancel")));
        assertNull("nothing is decided while the plan is being written", PlanFirst.decision(writing, "cancel", null, "r"));
        PlanFirst.Draft undigested = new PlanFirst.Draft("root", "d1", 1, "", "awaiting_confirmation", "");
        undigested.actions.add("cancel");
        assertNull("a decision always names the digest it confirms", PlanFirst.decision(undigested, "cancel", null, "r"));
    }

    @Test public void aDraftingRevisionReleasesTheLock() throws Exception {
        PlanFirst.Lock lock = new PlanFirst.Lock("req", "approve", "d1", 1);
        assertTrue("the next revision is being written: the locked one is closed", PlanFirst.closed(PlanFirst.parse("root", drafting(2)), lock));
        assertFalse("the same revision is not proof", PlanFirst.closed(PlanFirst.parse("root", drafting(1).put("draft_id", "d1")), lock));

        Script moot = new Script(drafting(2), 404, 404);
        PlanFirst.Check other = PlanFirst.verify("root", lock, moot);
        assertNull(other.receipt); assertTrue("a drafting revision settles the lost decision", other.moved);
        assertNotNull(other.latest); assertEquals("drafting", other.latest.state); assertEquals(2, moot.receiptReads);

        // This phone's own revise committed between the reads: the drafting revision is its result, not someone else's.
        PlanFirst.Lock revise = new PlanFirst.Lock("rev", "revise", "d1", 1);
        JSONObject receipt = new JSONObject().put("request_id", "rev").put("root_task_id", "root").put("action", "revise")
                .put("revision", 1).put("state", "superseded").put("next_revision", 2);
        Script raced = new Script(drafting(2), 404, receipt);
        PlanFirst.Check late = PlanFirst.verify("root", revise, raced);
        assertSame(receipt, late.receipt); assertFalse(late.moved); assertTrue(PlanFirst.validReceipt(late.receipt, "root", revise));
    }

    @Test public void decisionBodiesCarryTheDraftIdentity() throws Exception {
        PlanFirst.Draft d = PlanFirst.parse("root", draft("awaiting_confirmation", 1, "approve", "revise", "cancel"));
        JSONObject approve = PlanFirst.decision(d, "approve", null, "req");
        assertEquals("req", approve.getString("request_id")); assertEquals("d1", approve.getString("draft_id"));
        assertEquals(1, approve.getInt("revision")); assertEquals("sha", approve.getString("plan_digest")); assertFalse(approve.has("comments"));
        JSONObject revise = PlanFirst.decision(d, "revise", "  split QA  ", "req2");
        assertEquals("api", revise.getJSONArray("comments").getJSONObject(0).getString("key"));
        assertEquals("split QA", revise.getJSONArray("comments").getJSONObject(0).getString("text"));
        assertNull("a revision needs a note", PlanFirst.decision(d, "revise", "  ", "r"));
        assertNull("notes are bounded", PlanFirst.decision(d, "revise", new String(new char[PlanFirst.MAX_CHARS + 1]).replace('\0', 'x'), "r"));
        PlanFirst.Draft closed = PlanFirst.parse("root", draft("approved", 1));
        assertNull("only allowed actions are sent", PlanFirst.decision(closed, "approve", null, "r"));
        assertEquals(32, PlanFirst.requestId().length()); assertNotEquals(PlanFirst.requestId(), PlanFirst.requestId());
    }

    @Test public void receiptsAndLocksMatchTheExactRequest() throws Exception {
        PlanFirst.Lock lock = new PlanFirst.Lock("req", "revise", "d1", 1);
        JSONObject receipt = new JSONObject().put("request_id", "req").put("root_task_id", "root").put("action", "revise")
                .put("revision", 1).put("state", "superseded").put("next_revision", 2);
        assertTrue(PlanFirst.validReceipt(receipt, "root", lock));
        assertFalse(PlanFirst.validReceipt(receipt.put("next_revision", 3), "root", lock));
        JSONObject approved = new JSONObject().put("request_id", "a").put("root_task_id", "root").put("action", "approve").put("revision", 1).put("state", "approved");
        assertTrue(PlanFirst.validReceipt(approved, "root", new PlanFirst.Lock("a", "approve", "d1", 1)));
        assertFalse(PlanFirst.validReceipt(approved, "root", new PlanFirst.Lock("b", "approve", "d1", 1)));
        assertTrue("a newer revision closes the lock", PlanFirst.closed(PlanFirst.parse("root", draft("awaiting_confirmation", 2)), lock));
        assertFalse("the same draft still waiting keeps it", PlanFirst.closed(PlanFirst.parse("root", draft("awaiting_confirmation", 1)), lock));
        assertTrue(PlanFirst.closed(PlanFirst.parse("root", draft("cancelled", 1)), lock));
    }

    @Test public void onlyListedErrorsProveNothingRan() {
        assertTrue(PlanFirst.definite(409, "plan_stale"));
        assertTrue(PlanFirst.definite(400, "invalid_plan_decision"));
        assertFalse("wrong status for the code", PlanFirst.definite(500, "plan_stale"));
        assertFalse(PlanFirst.definite(502, ""));
        assertEquals("plan_busy", PlanFirst.code("{\"error\":\"x\",\"code\":\"plan_busy\"}"));
        assertEquals("", PlanFirst.code("<html>"));
        assertTrue(PlanFirst.reason("plan_busy", true).contains("没有执行"));
    }

    @Test public void every403ProvesTheDecisionDidNotRun() {
        // The remote-access CSRF answer is 403 {"error":"CSRF token required"} with no code, and the phone never reads 403 bodies.
        assertEquals("csrf_required", PlanFirst.rejected(403, ""));
        assertEquals("csrf_required", PlanFirst.rejected(403, "csrf_required"));
        assertEquals("plan_stale", PlanFirst.rejected(409, "plan_stale"));
        assertNull("unknown outcome locks the card", PlanFirst.rejected(500, ""));
        assertNull(PlanFirst.rejected(502, "plan_stale"));
        assertNull("transport failure", PlanFirst.rejected(0, ""));
    }

    /** Scripted read-only answers: a JSONObject is returned, an Integer status is thrown as that HTTP failure. */
    private static final class Script implements PlanFirst.Reads {
        final java.util.ArrayDeque<Object> receipts = new java.util.ArrayDeque<>(); JSONObject plan; int receiptReads, planReads;
        Script(JSONObject plan, Object... receipts) { this.plan = plan; this.receipts.addAll(java.util.Arrays.asList(receipts)); }
        @Override public JSONObject receipt() throws java.io.IOException {
            receiptReads++; Object next = receipts.poll();
            if (next instanceof JSONObject) return (JSONObject) next;
            int status = (Integer) next;
            throw new ApiClient.Failure(status, "HTTP " + status, status == 404 ? "{\"code\":\"plan_decision_not_found\"}" : "");
        }
        @Override public JSONObject plan() { planReads++; return plan; }
    }

    @Test public void verificationRechecksTheReceiptBeforeCallingItMoot() throws Exception {
        PlanFirst.Lock lock = new PlanFirst.Lock("req", "approve", "d1", 1);
        JSONObject receipt = new JSONObject().put("request_id", "req").put("root_task_id", "root").put("action", "approve").put("revision", 1).put("state", "approved");

        Script found = new Script(draft("approved", 1), receipt);
        PlanFirst.Check direct = PlanFirst.verify("root", lock, found);
        assertSame(receipt, direct.receipt); assertEquals(0, found.planReads);

        Script waiting = new Script(draft("awaiting_confirmation", 1), 404);
        PlanFirst.Check pending = PlanFirst.verify("root", lock, waiting);
        assertNull(pending.receipt); assertFalse("the plan still waits: keep the lock", pending.moved); assertEquals(1, waiting.receiptReads);

        // The decision committed between the first receipt read and the plan read: it took effect.
        Script raced = new Script(draft("approved", 1), 404, receipt);
        PlanFirst.Check late = PlanFirst.verify("root", lock, raced);
        assertSame(receipt, late.receipt); assertFalse(late.moved); assertEquals(2, raced.receiptReads);

        Script moot = new Script(draft("awaiting_confirmation", 2), 404, 404);
        PlanFirst.Check other = PlanFirst.verify("root", lock, moot);
        assertNull(other.receipt); assertTrue("only a second miss means another action handled it", other.moved); assertEquals(2, other.latest.revision);

        try { PlanFirst.verify("root", lock, new Script(draft("approved", 1), 500)); fail("an unknown error must not settle the lock"); }
        catch (ApiClient.Failure expected) { assertEquals(500, expected.status); }
    }
}
