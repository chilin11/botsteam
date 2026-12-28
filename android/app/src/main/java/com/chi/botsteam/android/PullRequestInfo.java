package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;
import java.util.regex.Pattern;

/** Answer of GET /api/pull-request (same words as web/pull-request.js). Pure logic; everything in it is GitHub's data. */
final class PullRequestInfo {
    static final class Check {
        final String name, bucket, state, link;
        Check(String name, String bucket, String state, String link) { this.name = name; this.bucket = bucket; this.state = state; this.link = link; }
        boolean failed() { return bucket.equals("fail") || bucket.equals("cancel"); }
        String label(boolean zh) {
            switch (bucket) {
                case "pass": return zh ? "通过" : "Passed";
                case "fail": return zh ? "未通过" : "Failed";
                case "cancel": return zh ? "已取消" : "Cancelled";
                case "pending": return zh ? "进行中" : "Running";
                case "skipping": return zh ? "跳过" : "Skipped";
                default: return state;
            }
        }
    }
    private static final Pattern LINK = Pattern.compile("(?i)https://[^\\s\"'<>\\\\]+");

    /** Why there is nothing to show; empty when a pull request was found. */
    final String reason, detail;
    final String title, url, state, head, base, review;
    final int number;
    final boolean draft, conflicts;
    final List<Check> checks = new ArrayList<>();

    private PullRequestInfo(String reason, String detail, JSONObject pr) {
        this.reason = reason; this.detail = SshState.bounded(detail, 600);
        number = pr.optInt("number"); title = ChatState.string(pr, "title"); url = link(ChatState.string(pr, "url")); state = ChatState.string(pr, "state");
        head = ChatState.string(pr, "headRefName"); base = ChatState.string(pr, "baseRefName"); review = ChatState.string(pr, "reviewDecision");
        draft = pr.optBoolean("isDraft"); conflicts = state.equals("OPEN") && ChatState.string(pr, "mergeable").equals("CONFLICTING");
    }
    /** What to show after a failed lookup, or null when the sign-in itself is over. */
    static PullRequestInfo failed(Exception error) {
        int status = error instanceof ApiClient.Failure ? ((ApiClient.Failure) error).status : 0;
        return status == 401 ? null : none(status == 404 || status == 405 ? "unsupported" : "lookup_failed", "");
    }
    static PullRequestInfo none(String reason, String detail) { return new PullRequestInfo(reason, detail, new JSONObject()); }
    static PullRequestInfo parse(JSONObject answer) {
        if (!answer.optBoolean("found")) {
            String reason = ChatState.string(answer, "reason");
            return none(reason.isEmpty() ? "lookup_failed" : reason, ChatState.string(answer, "detail"));
        }
        JSONObject pr = answer.optJSONObject("pull_request"); JSONArray rows = pr == null ? null : pr.optJSONArray("checks");
        if (pr == null || pr.optInt("number") <= 0 || rows == null && !pr.isNull("checks")) return none("lookup_failed", "");
        PullRequestInfo out = new PullRequestInfo("", "", pr);
        for (int i = 0; rows != null && i < rows.length(); i++) {
            JSONObject row = rows.optJSONObject(i); if (row == null) continue;
            String name = ChatState.string(row, "name"), workflow = ChatState.string(row, "workflow");
            out.checks.add(new Check(workflow.isEmpty() || workflow.equals(name) ? name : workflow + " / " + name, ChatState.string(row, "bucket"), ChatState.string(row, "state"), link(ChatState.string(row, "link"))));
        }
        return out;
    }
    /** An address that may be offered for opening, or empty. */
    static String link(String value) { return LINK.matcher(value).matches() ? value : ""; }
    /** One chat's pull request; logs are never asked for. A Bot's direct chat is named by the Bot, a thread by its ID. */
    static String query(String project, String conversation, String employee, boolean direct) {
        String chat = direct ? "&employee_id=" + encode(employee) : conversation.isEmpty() ? "" : "&conversation_id=" + encode(conversation);
        return "/api/pull-request?project_id=" + encode(project) + chat;
    }
    private static String encode(String value) {
        try { return java.net.URLEncoder.encode(value, "UTF-8"); } catch (java.io.UnsupportedEncodingException impossible) { throw new IllegalStateException(impossible); }
    }

    boolean found() { return reason.isEmpty(); }
    int count(String... buckets) { int n = 0; for (Check check : checks) if (java.util.Arrays.asList(buckets).contains(check.bucket)) n++; return n; }

    static String reasonText(String reason, boolean zh) {
        switch (reason) {
            case "gh_missing": return zh ? "电脑上没有找到 GitHub 命令行工具 gh。在电脑上安装并登录后即可查看（cli.github.com）。" : "GitHub’s command-line tool gh was not found on the computer. Install it there and sign in to see pull requests (cli.github.com).";
            case "gh_login": return zh ? "电脑上的 gh 尚未登录或登录已失效。请在电脑的终端运行 gh auth login。" : "gh on the computer is not signed in, or the sign-in expired. Run gh auth login in a terminal there.";
            case "not_github": return zh ? "这个项目没有指向 GitHub 的远端仓库。" : "This project has no remote repository on GitHub.";
            case "no_pull_request": return zh ? "没有找到这个会话的 PR。会查看本会话 Bot 创建的 PR、本会话转成的分支，以及目录当前所在的分支。" : "No pull request found for this chat. BotsTeam looks for one its Bots created, the branch its workspace was turned into, and the folder’s current branch.";
            case "not_git_repository": return zh ? "项目目录不是 Git 仓库。" : "The project folder is not a Git repository.";
            case "remote_project": return zh ? "SSH 项目暂不支持查看 PR。" : "Pull requests are not available for SSH projects yet.";
            case "unsupported": return zh ? "更新电脑端 BotsTeam 后即可在手机上查看 PR。" : "Update BotsTeam on the computer to see pull requests here.";
            default: return zh ? "读取失败，请稍后再试。" : "Could not read the pull request. Try again shortly.";
        }
    }
    String stateText(boolean zh) {
        switch (state) {
            case "MERGED": return zh ? "已合并" : "Merged";
            case "CLOSED": return zh ? "已关闭" : "Closed";
            default: return draft ? zh ? "草稿" : "Draft" : zh ? "进行中" : "Open";
        }
    }
    /** State · head → base · review · conflicts. */
    String facts(boolean zh) {
        List<String> out = new ArrayList<>(); out.add(stateText(zh)); out.add(head + " → " + base);
        if (review.equals("APPROVED")) out.add(zh ? "已批准" : "Approved");
        else if (review.equals("CHANGES_REQUESTED")) out.add(zh ? "要求修改" : "Changes requested");
        else if (review.equals("REVIEW_REQUIRED")) out.add(zh ? "等待审阅" : "Review required");
        if (conflicts) out.add(zh ? "有冲突" : "Has conflicts");
        return String.join(" · ", out);
    }
    String summary(boolean zh) {
        if (checks.isEmpty()) return zh ? "还没有检查。" : "No checks yet.";
        List<String> out = new ArrayList<>(); int failed = count("fail", "cancel"), pending = count("pending"), passed = count("pass"), skipped = count("skipping");
        if (failed > 0) out.add(zh ? failed + " 项未通过" : failed + " failed");
        if (pending > 0) out.add(zh ? pending + " 项进行中" : pending + " running");
        if (passed > 0) out.add(zh ? passed + " 项通过" : passed + " passed");
        if (skipped > 0) out.add(zh ? skipped + " 项跳过" : skipped + " skipped");
        return String.join(" · ", out);
    }
}
