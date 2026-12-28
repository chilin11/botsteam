package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;

/** Reads the computer's usage answers into {@link UsageModel}; anything inconsistent is no answer. */
final class UsageAnswers {
    private UsageAnswers() {}

    /** Token counts of a usage payload, or null when absent or inconsistent (never a guessed zero). */
    static UsageModel.Tokens tokens(JSONObject value) {
        if (value == null) return null;
        for (String key : new String[]{"input", "output", "cache_read", "cache_write", "total"}) if (!(value.opt(key) instanceof Number)) return null;
        return UsageModel.Tokens.of(value.optLong("input"), value.optLong("output"), value.optLong("cache_read"), value.optLong("cache_write"), value.optLong("total"));
    }
    /** Rounds of GET /api/tasks/{root}/conversation-usage; null unless the total equals the sum of its rounds. */
    static UsageModel.Conversation totals(JSONObject value, String project) {
        JSONArray turns = value.optJSONArray("turns");
        if (turns == null || !project.equals(ChatState.string(value, "project_id"))) return null;
        List<UsageModel.Round> rounds = new ArrayList<>();
        for (int i = 0; i < turns.length(); i++) {
            JSONObject turn = turns.optJSONObject(i); if (turn == null || ChatState.string(turn, "task_id").isEmpty()) return null;
            rounds.add(new UsageModel.Round(ChatState.string(turn, "task_id"), ChatState.string(turn, "status"), turn.optBoolean("ready"), turn.optBoolean("complete"),
                    tokens(turn.optJSONObject("tokens")), turn.optInt("bots"), turn.optInt("known_runs"), turn.optInt("missing_runs"), turn.optInt("partial_runs"), RunProgress.readSpeed(turn.optJSONObject("speed"))));
        }
        UsageModel.Conversation parsed = new UsageModel.Conversation(rounds);
        UsageModel.Tokens reported = tokens(value.optJSONObject("tokens"));
        if ((reported == null) != (parsed.tokens == null) || (reported != null && reported.total != parsed.tokens.total)) return null;
        return parsed;
    }
}
