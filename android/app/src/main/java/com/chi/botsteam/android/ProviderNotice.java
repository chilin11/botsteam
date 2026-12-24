package com.chi.botsteam.android;

/** Fixed chat copy only. Wire strings (including unknown codes) never become display text. */
final class ProviderNotice {
    private enum Reason {
        UNKNOWN("原因未知", "Cause unknown", "请在电脑上查看执行记录后再试。", "Check the execution details on the computer before retrying."),
        AUTH("服务商认证失败", "Provider authentication failed", "请在电脑上核对服务商密钥和认证方式。", "Check the provider credentials and authentication method on the computer."),
        PERMISSION("服务商拒绝访问", "Provider access denied", "请核对账号权限和模型访问资格。", "Check account permissions and model access."),
        QUOTA("服务商额度或账单受限", "Provider quota or billing limit", "请核对服务商额度和账单后再试。", "Check the provider quota and billing before retrying."),
        RATE("服务商限流", "Provider rate limit", "请稍后再试，或检查服务商的限流策略。", "Retry later or check the provider rate limits."),
        ACP_STALLED("Antigravity 长时间没有响应", "Antigravity stopped responding", "本轮已停止，未自动重发。重试前请先检查已完成的操作。", "This turn stopped without resending. Check completed actions before retrying."),
        NETWORK("模型请求网络异常", "Model request network error", "请检查电脑的网络、代理及服务商连接。", "Check the computer’s network, proxy and connection to the provider."),
        UNAVAILABLE("服务商暂时不可用", "Provider temporarily unavailable", "请检查服务商状态，稍后再试。", "Check the provider status and retry later."),
        UPSTREAM_AUTH("服务商上游凭据池暂时不可用", "Upstream credential pool unavailable", "请检查服务商上游凭据池状态，或稍后再试。", "Check the provider’s upstream credential pool or retry later."),
        UPSTREAM_COOLDOWN("模型的上游账号均在冷却", "All upstream accounts for this model are cooling down", "网关恢复时间超出重试窗口，本次未等待。", "The gateway's reset is beyond the retry window; this attempt stopped without waiting."),
        REQUEST("服务商拒绝了请求参数", "Provider rejected the request parameters", "请核对模型、协议及请求参数。", "Check the model, protocol and request parameters."),
        NOT_FOUND("服务商未找到请求的资源", "Provider resource not found", "请核对模型 ID、服务地址和账号权限。", "Check the model ID, endpoint and account access."),
        IMAGE("图像模型参数不受支持", "Unsupported image model parameter", "请核对图像工具的参数。", "Check the image tool parameters."),
        IMAGE_INVALID("服务商无法处理对话中的图片", "Provider could not process an image", "请求里有损坏、截断、过大或格式不支持的图片；后续请求会略去这类图片，可直接继续。", "An image was corrupt, truncated, oversized or unsupported; later requests omit such images, so you can continue."),
        EXIT("Pi 进程意外退出", "Pi process exited unexpectedly", "请在电脑上检查运行环境后再试。", "Check the runtime on the computer before retrying."),
        START("Pi 进程启动失败", "Pi could not start", "请检查电脑上的 Pi 程序和工作目录。", "Check the Pi executable and workspace on the computer."),
        SSH("SSH 未连接", "SSH not connected", "请重新连接工作目录所在的 SSH 主机。", "Reconnect to the SSH host for this workspace."),
        MISSING("未配置模型", "No model configured", "请在电脑的设置中添加服务商并选择模型。", "Add a provider and select a model in Settings on the computer."),
        INTERRUPTED("上游任务已被用户打断", "Upstream task interrupted by the user", "请先检查上游任务。", "Check the upstream task first."),
        MODEL("所选模型已不可用", "Selected model is unavailable", "请在电脑上重新选择模型，或重新添加服务商。", "Select another model or add the provider again on the computer.");
        final String zh, en, tipZh, tipEn;
        Reason(String zh, String en, String tipZh, String tipEn) { this.zh = zh; this.en = en; this.tipZh = tipZh; this.tipEn = tipEn; }
    }

    private final Reason reason;
    private final String detailZh, detailEn;
    private final int http, attempt, max, delay, reset;
    private ProviderNotice(Reason reason, int http, String detailZh, String detailEn, int attempt, int max, int delay) {
        this(reason, http, detailZh, detailEn, attempt, max, delay, -1);
    }
    private ProviderNotice(Reason reason, int http, String detailZh, String detailEn, int attempt, int max, int delay, int reset) {
        this.reason = reason; this.http = http; this.detailZh = detailZh; this.detailEn = detailEn;
        this.attempt = attempt; this.max = max; this.delay = delay; this.reset = reset;
    }
    private static int bounded(Object value, int min, int max) {
        if (!(value instanceof Integer || value instanceof Long)) return -1;
        long n = ((Number) value).longValue(); return n >= min && n <= max ? (int)n : -1;
    }
    private static int http(Object value) {
        return switch (bounded(value, 400, 599)) { case 400,401,403,404,408,429,500,502,503,504 -> ((Number)value).intValue(); default -> 0; };
    }
    static ProviderNotice retry(String category, Object status, String detail, Object attempt, Object max, Object delay) {
        int http = http(status), limit = bounded(max, 1, 100);
        Reason reason = switch (category) {
            case "quota" -> Reason.QUOTA; case "rate_limit" -> Reason.RATE; case "network" -> Reason.NETWORK;
            case "overloaded" -> unavailable(http, detail); default -> Reason.UNKNOWN;
        };
        return new ProviderNotice(reason, http, "", "", bounded(attempt, 1, limit), limit, bounded(delay, 0, 3_600_000));
    }
    private static Reason unavailable(int http, String detail) {
        return http == 503 && "upstream_auth_unavailable".equals(detail) ? Reason.UPSTREAM_AUTH : Reason.UNAVAILABLE;
    }
    static ProviderNotice failure(String source, String code, Object status, String detail) { return failure(source, code, status, detail, null); }
    /** resetSeconds: the provider's own quota/rate-limit reset hint (1 s–7 d), shown as fixed copy. */
    static ProviderNotice failure(String source, String code, Object status, String detail, Object resetSeconds) {
        int http = 0; Reason reason = Reason.UNKNOWN; String zh = "", en = "";
        if (source.equals("agent") && code.equals("acp_no_progress")) {
            reason = Reason.ACP_STALLED;
        } else if (source.equals("model") || source.equals("agent")) {
            http = http(status);
            reason = switch (code) {
                case "authentication" -> Reason.AUTH; case "permission" -> Reason.PERMISSION; case "quota" -> Reason.QUOTA;
                case "rate_limit" -> http == 429 && "upstream_pool_cooldown".equals(detail) ? Reason.UPSTREAM_COOLDOWN : Reason.RATE;
                case "network" -> Reason.NETWORK; case "unavailable" -> unavailable(http, detail);
                case "invalid_request" -> Reason.REQUEST; case "not_found" -> Reason.NOT_FOUND; case "image_parameter" -> Reason.IMAGE; case "image_invalid" -> Reason.IMAGE_INVALID; default -> Reason.UNKNOWN;
            };
            if (reason == Reason.NETWORK) {
                switch (detail) {
                    case "connection_reset": zh = "连接被重置"; en = "Connection reset"; break;
                    case "connection_closed": zh = "连接意外关闭"; en = "Connection closed unexpectedly"; break;
                    case "connection_refused": zh = "连接被拒绝"; en = "Connection refused"; break;
                    case "timeout": zh = "连接超时"; en = "Connection timed out"; break;
                }
            }
        } else if (source.equals("process")) {
            reason = switch (code) { case "process_start" -> Reason.START; case "process_exit" -> Reason.EXIT; case "model_unavailable" -> Reason.MODEL; default -> Reason.UNKNOWN; };
        }
        int reset = reason == Reason.QUOTA || reason == Reason.RATE || reason == Reason.UPSTREAM_COOLDOWN ? bounded(resetSeconds, 1, 604_800) : -1;
        return new ProviderNotice(reason, http, zh, en, -1, -1, -1, reset);
    }
    /** Same wording as the desktop's resetText. */
    static String resetText(int seconds, boolean zh) {
        int h = seconds / 3600, m = seconds % 3600 / 60, sec = seconds % 60;
        StringBuilder span = new StringBuilder();
        if (h > 0) span.append(zh ? h + " 小时" : h + " h");
        if (m > 0) span.append(zh ? "" : span.length() > 0 ? " " : "").append(zh ? m + " 分钟" : m + " min");
        if (h == 0 && sec > 0) span.append(zh ? "" : span.length() > 0 ? " " : "").append(zh ? sec + " 秒" : sec + " s");
        return zh ? "服务商提示约 " + span + "后重置。" : "Provider says it resets in about " + span + ".";
    }
    private String cause(boolean zh) {
        String label = zh ? reason.zh : reason.en;
        if (!detailEn.isEmpty()) label += " · " + (zh ? detailZh : detailEn);
        return http == 0 ? label : label + " · HTTP " + http;
    }
    String retryText(boolean zh, boolean active) { return retryText(zh, active, true); }
    private String retryText(boolean zh, boolean active, boolean showCause) {
        String label = active ? (zh ? "模型请求重试中" : "Retrying model request") : (zh ? "最近一次重试" : "Last retry");
        if (attempt > 0) label += " " + attempt + "/" + max;
        if (showCause) label += " · " + cause(zh);
        if (delay >= 0) {
            String interval = delay % 1000 == 0 ? delay / 1000 + (zh ? " 秒" : " s") : delay + (zh ? " 毫秒" : " ms");
            label += (zh ? " · 该次间隔 " : " · Retry interval: ") + interval;
        }
        return label;
    }
    static final ProviderNotice UNKNOWN_FAILURE = failure("", "", null, "");
    static ProviderNotice legacyFailure(String summary) {
        // Known engine summaries only; in particular, never extract HTTP codes from free text.
        Reason reason = switch (summary) {
            case "No model configured: add a model service in Settings → Providers, then send again" -> Reason.MISSING;
            case "Not executed: upstream was interrupted by the user" -> Reason.INTERRUPTED;
            default -> SshState.offlineSummary(summary) ? Reason.SSH : Reason.UNKNOWN;
        };
        return reason == Reason.UNKNOWN ? UNKNOWN_FAILURE : new ProviderNotice(reason, 0, "", "", -1, -1, -1);
    }
    /** Same-Bot model fallback notice: bounded provider/model IDs plus fixed copy only. */
    static String fallbackText(String from, String to, String code, String skipped, boolean zh) {
        if (!skipped.isEmpty()) {
            String why = switch (skipped) {
                case "bot_unavailable" -> zh ? "此 Bot 当前不可用" : "this Bot is unavailable";
                case "antigravity_not_allowed" -> zh ? "Antigravity 不能用于此任务" : "Antigravity is not allowed for this task";
                case "model_not_configured" -> zh ? "备用模型已不在配置中" : "the fallback model is no longer configured";
                case "antigravity_ssh_attachments_unsupported" -> zh ? "SSH Antigravity 不支持本任务的附件" : "SSH Antigravity does not support this task’s attachments";
                case "loop_round_limit" -> zh ? "Loop 轮数已用完" : "the Loop round limit was reached";
                default -> "";
            };
            if (why.isEmpty()) return "";
            return zh ? "未切换到备用模型 " + to + "：" + why + "。" : "Fallback model " + to + " not used: " + why + ".";
        }
        String cause = failure(code.equals("model_unavailable") ? "process" : "model", code, null, "").cause(zh);
        return zh ? from + " 失败（" + cause + "），此 Bot 已改用备用模型 " + to + " 继续本任务；失败那次可能留下部分改动。"
                : from + " failed (" + cause + "). This Bot continues the task on its fallback model " + to + "; the failed attempt may have left partial changes.";
    }
    String failureText(boolean zh, ProviderNotice lastRetry) {
        String cause = cause(zh);
        String history = lastRetry == null ? "" : "\n" + lastRetry.retryText(zh, false, !lastRetry.cause(zh).equals(cause));
        String reset = this.reset > 0 ? "\n" + resetText(this.reset, zh) : "";
        return (zh ? "任务失败：" : "Task failed: ") + cause + history + reset + "\n" + (zh ? reason.tipZh : reason.tipEn);
    }
}
