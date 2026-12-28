package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.junit.Before;
import org.junit.BeforeClass;
import org.junit.Test;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.net.URLConnection;
import java.net.URLStreamHandler;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** The real client against scripted answers; only the socket is replaced. */
public final class ApiClientSyncTest {
    private static final class Answer { int status = 200; String type = "application/json"; String encoding; byte[] body; Answer(byte[] body) { this.body = body; } }
    private static final Map<String, Answer> answers = new HashMap<>();
    private static final List<Exchange> sent = new ArrayList<>();
    private static final class Exchange extends HttpURLConnection {
        final Map<String, String> headers = new LinkedHashMap<>();
        Exchange(URL url) { super(url); sent.add(this); }
        private Answer answer() { Answer answer = answers.get(url.getPath()); if (answer == null) throw new AssertionError(url); return answer; }
        @Override public void setRequestProperty(String key, String value) { headers.put(key, value); }
        @Override public void connect() {}
        @Override public void disconnect() {}
        @Override public boolean usingProxy() { return false; }
        @Override public int getResponseCode() { return answer().status; }
        @Override public String getContentType() { return answer().type; }
        @Override public Map<String, List<String>> getHeaderFields() { String encoding = answer().encoding; return encoding == null ? Collections.emptyMap() : Collections.singletonMap("content-encoding", Collections.singletonList(encoding)); }
        @Override public InputStream getInputStream() { return new ByteArrayInputStream(answer().body); }
        @Override public InputStream getErrorStream() { return getInputStream(); }
        @Override public java.io.OutputStream getOutputStream() { return new ByteArrayOutputStream(); }
    }
    @BeforeClass public static void install() {
        URL.setURLStreamHandlerFactory(protocol -> !protocol.equals("https") ? null : new URLStreamHandler() { @Override protected URLConnection openConnection(URL url) { return new Exchange(url); } });
    }
    private ApiClient client;
    @Before public void signIn() { answers.clear(); sent.clear(); client = new ApiClient("https://fixture.test", "botsteam_remote_session=x; Path=/; HttpOnly; Secure; SameSite=Strict; Max-Age=60"); }
    private static Answer json(String body) { return new Answer(body.getBytes(StandardCharsets.UTF_8)); }
    private String encodingOf(int index) { return sent.get(index).headers.get("Accept-Encoding"); }
    private static final String CAPABLE = "{\"csrf\":\"c\",\"remote\":true,\"mobile_sync\":{\"server_instance_id\":\"ins\",\"history_epoch\":\"e1\",\"versions\":[1],\"features\":[\"turn_snapshot\",\"scoped_stream\",\"delta_merge\",\"thinking_detail\",\"gzip_json\"]}}";

    @Test public void theSessionDecidesWhichProtocolIsUsed() throws Exception {
        answers.put("/api/session", json("{\"csrf\":\"c\",\"remote\":true}")); client.refreshSession(); assertNull("older computer", client.mobileSync());
        answers.put("/api/session", json(CAPABLE)); client.refreshSession(); assertEquals(new MobileSyncProtocol.Host("ins", "e1"), client.mobileSync());
        client.refuseMobileSync(); assertNull(client.mobileSync()); client.refreshSession(); assertNull("for the whole sign-in", client.mobileSync());
        for (Exchange exchange : sent) assertEquals("identity", exchange.headers.get("Accept-Encoding"));
    }
    @Test public void compressedJsonIsReadOnlyWhereItWasAskedFor() throws Exception {
        Answer tasks = new Answer(JsonBodyTest.gzip("[{\"id\":\"t\"}]".getBytes(StandardCharsets.UTF_8))); tasks.encoding = "gzip"; answers.put("/api/tasks", tasks);
        assertEquals("t", client.getArray("/api/tasks?project_id=p").getJSONObject(0).getString("id")); assertEquals("gzip", encodingOf(0));
        tasks.encoding = "gzip, gzip"; assertThrows(ApiClient.Failure.class, () -> client.getArray("/api/tasks?project_id=p"));
        answers.put("/api/files/download", new Answer(new byte[]{1, 2, 3})); client.download("/api/files/download?path=a", new ByteArrayOutputStream(), 100, null); assertEquals("identity", encodingOf(2));
        answers.put("/api/status", json("{}")); client.getObject("/api/status"); assertEquals("identity", encodingOf(3));
    }
    @Test public void theStreamKeepsItsCursorAndReportsWhyItWasRefused() throws Exception {
        Answer refused = json("{\"code\":\"history_epoch_changed\",\"reset\":true}"); refused.status = 409; answers.put("/api/mobile/events", refused);
        ApiClient.Failure failure = assertThrows(ApiClient.Failure.class, () -> client.stream("/api/mobile/events?v=1&after_id=7", 7, (id, type, data) -> {}));
        assertEquals(MobileSyncProtocol.Fault.RESET, MobileSyncProtocol.fault(failure)); assertEquals("7", sent.get(0).headers.get("Last-Event-ID")); assertEquals("identity", encodingOf(0));
        Answer open = json("event: sync_open\ndata: {\"sync_version\":1}\n\nid: 9\ndata: {\"id\":9,\"type\":\"x\"}\n\n"); open.type = "text/event-stream"; answers.put("/api/mobile/events", open);
        List<String> seen = new ArrayList<>(); client.stream("/api/mobile/events?v=1&after_id=0", 0, (id, type, data) -> seen.add(id + type)); assertEquals("0sync_open", seen.get(0)); assertEquals("9message", seen.get(1));
        assertNull("no header at the very start", sent.get(1).headers.get("Last-Event-ID"));
    }
    @Test public void aMissingRouteIsToldFromAMissingChat() {
        Answer missing = new Answer("404 page not found".getBytes(StandardCharsets.UTF_8)); missing.status = 404; missing.type = "text/plain"; answers.put("/api/mobile/sync", missing);
        assertEquals(MobileSyncProtocol.Fault.UNSUPPORTED, MobileSyncProtocol.fault(assertThrows(ApiClient.Failure.class, () -> client.getObject("/api/mobile/sync?v=1"))));
        Answer gone = json("{\"code\":\"scope_not_found\",\"error\":\"scope not found\"}"); gone.status = 404; answers.put("/api/mobile/sync", gone);
        assertEquals(MobileSyncProtocol.Fault.GONE, MobileSyncProtocol.fault(assertThrows(ApiClient.Failure.class, () -> client.getObject("/api/mobile/sync?v=1"))));
    }
}
