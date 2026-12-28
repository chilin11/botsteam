package com.chi.botsteam.android;

import java.io.IOException;
import java.io.InterruptedIOException;
import java.net.ConnectException;
import java.net.NoRouteToHostException;
import java.net.SocketTimeoutException;
import java.net.UnknownHostException;

/** UI-thread-owned foreground connection policy, independent of Android/networking. */
final class ConnectionPolicy {
    enum State { PAUSED, RECONNECTING, LIVE, FAILED }

    /** Why a sign-in or request failed; decides the message and whether waiting can help. */
    enum Problem {
        /** The server answered and refused (Token, remote access switch, pairing, 4xx). */
        REJECTED,
        /** TLS certificate or hostname verification failed. Never retried automatically. */
        CERTIFICATE,
        /** DNS could not resolve the name (often: no network yet). */
        NO_ADDRESS,
        /** Nothing accepted the connection: computer asleep, App closed, other network. */
        UNREACHABLE,
        /** Connected or connecting, but no answer in time. */
        TIMEOUT,
        /** A tunnel/proxy answered for a computer that is offline (502/503/504/52x/530). */
        SERVER_DOWN,
        /** Any other network interruption (reset, closed, lost). */
        NETWORK
    }

    private static final long[] BACKOFF_MS = {1000, 2000, 4000, 8000, 15000, 30000};
    private static final long[] RESTORE_MS = {2000, 4000, 8000, 15000, 30000};
    private int failures;
    private State state = State.PAUSED;

    State state() { return state; }
    void reset() { failures = 0; state = State.PAUSED; }
    void starting() { if (state != State.FAILED) state = State.RECONNECTING; }
    void ready() { failures = 0; state = State.LIVE; }
    void pause() { if (state != State.FAILED) state = State.PAUSED; }
    void fail() { state = State.FAILED; }
    long disconnected() {
        state = State.RECONNECTING;
        long delay = BACKOFF_MS[Math.min(failures, BACKOFF_MS.length - 1)];
        if (failures < BACKOFF_MS.length - 1) failures++;
        return delay;
    }
    /** The device got (another) network: the next reconnect starts from the shortest delay. */
    void networkReturned() { failures = 0; }
    long pollDelay(boolean running) { return snapshotDelay(state == State.LIVE, running); }
    static long snapshotDelay(boolean live, boolean running) { return live ? (running ? 15000 : 60000) : 6000; }

    /** Delay before automatic sign-in attempt number {@code attempt} (1-based) with saved credentials. */
    static long restoreDelay(int attempt) { return RESTORE_MS[Math.max(0, Math.min(attempt - 1, RESTORE_MS.length - 1))]; }

    static Problem classify(Throwable error) {
        if (error instanceof ApiClient.Failure) {
            ApiClient.Failure failure = (ApiClient.Failure) error;
            if (failure.status > 0) return serverStatus(failure.status);
            if (failure.transport) return failure.getMessage() != null && failure.getMessage().contains("timed out") ? Problem.TIMEOUT : Problem.NETWORK;
            return failure.getMessage() != null && failure.getMessage().startsWith("HTTPS certificate") ? Problem.CERTIFICATE : Problem.REJECTED;
        }
        if (error instanceof NativeClient.PairRejected) return serverStatus(((NativeClient.PairRejected) error).status);
        if (error instanceof NativeClient.Failure) {
            int status = ((NativeClient.Failure) error).status;
            if (status > 0) return serverStatus(status);
            return error.getMessage() != null && error.getMessage().startsWith("The request timed out") ? Problem.TIMEOUT : Problem.REJECTED;
        }
        if (error instanceof javax.net.ssl.SSLHandshakeException || error instanceof javax.net.ssl.SSLPeerUnverifiedException) return Problem.CERTIFICATE;
        if (error instanceof UnknownHostException) return Problem.NO_ADDRESS;
        if (error instanceof ConnectException || error instanceof NoRouteToHostException) return Problem.UNREACHABLE;
        if (error instanceof SocketTimeoutException) return Problem.TIMEOUT;
        if (error instanceof InterruptedIOException && error.getMessage() != null && error.getMessage().contains("timeout")) return Problem.TIMEOUT;
        if (error instanceof IOException) return Problem.NETWORK;
        return Problem.REJECTED;
    }

    private static Problem serverStatus(int status) {
        return status == 502 || status == 503 || status == 504 || (status >= 520 && status <= 530) ? Problem.SERVER_DOWN : Problem.REJECTED;
    }

    /** Waiting and trying again can fix it without the user changing anything. */
    static boolean retryable(Problem problem) {
        return problem != Problem.REJECTED && problem != Problem.CERTIFICATE;
    }

    /** What to tell the user about a failed request of a signed-in phone (anything but 401, which signs out). */
    static String message(Exception error, boolean mutation, boolean zh, boolean lan) {
        String message; Problem problem = classify(error); int status = error instanceof ApiClient.Failure ? ((ApiClient.Failure) error).status : 0;
        if (status == 403) message = zh ? "操作被拒绝，请检查电脑端的远程访问或权限。" : "Access denied. Check remote access and permissions on the computer.";
        else if (status == 409) message = zh ? "电脑上的状态已变化，等界面同步后再试。" : "State changed on the computer. Wait for it to sync, then try again.";
        else if (MobileSyncProtocol.fault(error) == MobileSyncProtocol.Fault.GONE) message = zh ? "这个会话已不在电脑上。" : "This chat no longer exists on the computer.";
        else if (TaskPage.tooLarge(error)) message = zh ? "这段会话有一轮内容超过 8 MB，手机无法加载，重试也不会成功。请在电脑上查看。" : "One turn of this chat is over 8 MB, so the phone can't load it and retrying won't help. View it on the computer.";
        else if (status > 0) message = (zh ? "服务器未接受请求" : "Server rejected the request") + " (HTTP " + status + ")";
        else if (problem == Problem.REJECTED) message = zh ? "服务器返回了无法识别的响应，请稍后重试。" : "The server returned an unexpected response. Try again shortly.";
        else if (problem == Problem.NETWORK) message = mutation ? zh ? "连接中断。" : "Connection interrupted." : zh ? "连接中断，恢复后会自动同步。" : "Connection interrupted; it syncs again once the network is back.";
        else message = text(problem, zh, lan);
        return !mutation ? message : message + (zh ? " 这次操作没有自动重发，恢复后请先确认结果再重试。" : " The action was not resent; once reconnected, check the result before retrying.");
    }

    /** One sentence per failure kind; never echoes server bodies. */
    static String text(Problem problem, boolean zh, boolean lan) {
        switch (problem) {
            case CERTIFICATE: return zh ? "HTTPS 证书验证失败，请检查服务器证书。" : "HTTPS certificate verification failed.";
            case NO_ADDRESS: return zh ? "找不到服务器地址（域名无法解析）。请检查网络或地址。" : "Server address not found (DNS). Check the network or the address.";
            case UNREACHABLE: return lan ? zh ? "电脑没有响应：确认 BotsTeam 已打开、电脑未休眠，且手机与电脑在同一 Wi‑Fi。" : "The computer did not answer: make sure BotsTeam is open, the computer is awake and both are on the same Wi‑Fi."
                    : zh ? "服务器没有响应：确认电脑上的 BotsTeam 与隧道 / 反向代理正在运行。" : "The server did not answer: make sure BotsTeam and its tunnel / reverse proxy are running.";
            case TIMEOUT: return zh ? "连接超时：网络较慢，或电脑暂时没有响应。" : "Connection timed out: slow network, or the computer is not responding.";
            case SERVER_DOWN: return zh ? "隧道已连通，但电脑上的 BotsTeam 没有响应。请确认电脑已开机、App 正在运行。" : "The tunnel answered, but BotsTeam on the computer did not. Make sure the computer is on and the App is running.";
            case NETWORK: return zh ? "连接中断，请检查网络。" : "Connection interrupted. Check the network.";
            default: return zh ? "连接被拒绝，请检查 Token 和远程访问开关。" : "Connection rejected. Check the Token and remote access switch.";
        }
    }
}
