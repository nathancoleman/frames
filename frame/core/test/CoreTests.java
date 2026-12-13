import com.nathancoleman.frames.core.FrameConfig;
import com.nathancoleman.frames.core.Frame;
import com.nathancoleman.frames.core.HttpServer;
import com.nathancoleman.frames.core.Json;
import com.nathancoleman.frames.core.PhotoStore;
import com.nathancoleman.frames.core.Provisioning;
import com.nathancoleman.frames.core.Slideshow;

import java.io.File;
import java.io.IOException;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import java.util.Map;

/** Dependency-free tests for the frame core. Run with frame/test.sh. */
public final class CoreTests {
    private static int passed, failed;

    public static void main(String[] args) throws Exception {
        run("json round trip", CoreTests::jsonRoundTrip);
        run("config persists and validates", CoreTests::config);
        run("photo store add, dedupe, reorder, delete, recover", CoreTests::photoStore);
        run("slideshow sleep window", CoreTests::sleepWindow);
        run("slideshow next/previous/show", CoreTests::slideshowCommands);
        run("api: pairing, auth, photos, settings", CoreTests::api);
        run("api: pairing lockout", CoreTests::pairingLockout);
        run("provisioning: setup -> connect -> online, and failure", CoreTests::provisioning);
        run("provisioning: slow router, frame retries saved network from setup", CoreTests::savedRetry);
        System.out.println(passed + " passed, " + failed + " failed");
        System.exit(failed == 0 ? 0 : 1);
    }

    interface T { void run() throws Exception; }

    static void run(String name, T t) {
        try {
            t.run();
            passed++;
            System.out.println("ok   " + name);
        } catch (Throwable e) {
            failed++;
            System.out.println("FAIL " + name);
            e.printStackTrace(System.out);
        }
    }

    static void check(boolean cond, String msg) {
        if (!cond) throw new AssertionError(msg);
    }

    static void eq(Object expected, Object actual) {
        if (expected == null ? actual != null : !expected.equals(actual)) {
            throw new AssertionError("expected <" + expected + "> but was <" + actual + ">");
        }
    }

    static File tempDir() throws IOException {
        File f = File.createTempFile("frametest", "");
        f.delete();
        f.mkdirs();
        return f;
    }

    static final byte[] JPEG = {(byte) 0xFF, (byte) 0xD8, (byte) 0xFF, (byte) 0xE0, 1, 2, 3, 4};

    /** Pretends every JPEG-looking file is 1200x800. */
    static final PhotoStore.ImageInspector FAKE_INSPECTOR = new PhotoStore.ImageInspector() {
        public int[] size(File f) throws IOException {
            byte[] b = com.nathancoleman.frames.core.Files2.read(f);
            if (b.length > 4 && b[4] == 9) throw new IOException("corrupt");
            return new int[] {1200, 800};
        }

        public void writeThumbnail(File f, File out, int maxEdge) throws IOException {
            com.nathancoleman.frames.core.Files2.writeAtomic(out, JPEG);
        }
    };

    static void jsonRoundTrip() {
        String s = "{\"a\":1,\"b\":[true,false,null,\"x\\\"y\\n\"],\"c\":{\"d\":2.5},\"e\":\"\\u00e9\"}";
        Map<String, Object> m = Json.parseObject(s);
        eq(1L, m.get("a"));
        eq(2.5, ((Map<?, ?>) m.get("c")).get("d"));
        eq("é", m.get("e"));
        eq(s.replace("\\u00e9", "é"), Json.write(m));
        try {
            Json.parse("{\"a\":1} x");
            throw new AssertionError("trailing text accepted");
        } catch (IllegalArgumentException expected) {
        }
    }

    static void config() throws Exception {
        File dir = tempDir();
        FrameConfig c = new FrameConfig(new File(dir, "config.json"));
        String id = c.id();
        String code = c.code();
        eq(8, code.length());
        check(c.hotspotSsid().startsWith("Frame-"), "ssid");
        String token = c.addDevice("iPhone");
        check(c.isValidToken(token), "token valid");
        check(!c.isValidToken(token + "x"), "wrong token rejected");
        c.updateSettings(Json.obj("intervalSeconds", 60L, "sleepStart", "22:00", "sleepEnd", "07:00"));
        try {
            c.updateSettings(Json.obj("intervalSeconds", 1L));
            throw new AssertionError("interval 1 accepted");
        } catch (IllegalArgumentException expected) {
        }
        try {
            c.updateSettings(Json.obj("sleepStart", "25:00"));
            throw new AssertionError("bad time accepted");
        } catch (IllegalArgumentException expected) {
        }
        FrameConfig again = new FrameConfig(new File(dir, "config.json"));
        eq(id, again.id());
        eq(code, again.code());
        eq(60, again.settings().intervalSeconds);
        eq("22:00", again.settings().sleepStart);
        check(again.isValidToken(token), "token survives restart");
        check(!new String(com.nathancoleman.frames.core.Files2.read(new File(dir, "config.json")), "UTF-8").contains(token),
                "raw token not stored");
        again.forgetDevices();
        check(!again.isValidToken(token), "forget");
        check(!code.equals(again.code()), "code rotates on forget");
    }

    static void photoStore() throws Exception {
        File dir = tempDir();
        PhotoStore s = new PhotoStore(dir, FAKE_INSPECTOR);
        final int[] changes = {0};
        s.addListener(() -> changes[0]++);
        PhotoStore.Photo a = s.add(JPEG, "a");
        PhotoStore.Photo again = s.add(JPEG, "a");
        eq(a.id, again.id);
        s.add(JPEG, "b");
        s.add(JPEG, null);
        eq(3, s.list().size());
        eq(1200, s.get("a").width);
        try {
            s.add(new byte[] {1, 2, 3, 4}, "c");
            throw new AssertionError("non-JPEG accepted");
        } catch (HttpServer.HttpError e) {
            eq(415, e.status);
        }
        try {
            s.add(new byte[] {(byte) 0xFF, (byte) 0xD8, 0, 0, 9}, "corrupt");
            throw new AssertionError("corrupt accepted");
        } catch (HttpServer.HttpError e) {
            eq(415, e.status);
        }
        check(!s.file("corrupt").exists(), "corrupt file removed");
        try {
            s.add(JPEG, "../etc");
            throw new AssertionError("bad id accepted");
        } catch (HttpServer.HttpError e) {
            eq(400, e.status);
        }
        String third = s.list().get(2).id;
        s.reorder(Arrays.asList(third, "b", "a"));
        eq("b", s.list().get(1).id);
        try {
            s.reorder(Arrays.asList("a", "b"));
            throw new AssertionError("partial order accepted");
        } catch (HttpServer.HttpError e) {
            eq(409, e.status);
        }
        check(s.delete("b"), "delete");
        check(!s.file("b").exists(), "file deleted");
        eq(5, changes[0]);
        // A photo on disk but not in the index is recovered on load.
        com.nathancoleman.frames.core.Files2.writeAtomic(new File(dir, "photos/orphan.jpg"), JPEG);
        PhotoStore reloaded = new PhotoStore(dir, FAKE_INSPECTOR);
        eq(Arrays.asList(third, "a", "orphan"), ids(reloaded));
    }

    static List<String> ids(PhotoStore s) {
        List<String> out = new ArrayList<>();
        for (PhotoStore.Photo p : s.list()) out.add(p.id);
        return out;
    }

    static final class RecordingRenderer implements Slideshow.Renderer {
        final List<String> shown = Collections.synchronizedList(new ArrayList<String>());
        volatile Boolean screen;

        public void show(PhotoStore.Photo photo, File file, String fit) { shown.add(photo.id); }
        public void showEmpty() { shown.add("(empty)"); }
        public void setScreenOn(boolean on) { screen = on; }
    }

    static void sleepWindow() throws Exception {
        File dir = tempDir();
        PhotoStore s = new PhotoStore(dir, FAKE_INSPECTOR);
        FrameConfig c = new FrameConfig(new File(dir, "config.json"));
        FrameConfig.Settings set = c.updateSettings(Json.obj("sleepStart", "22:00", "sleepEnd", "07:00"));
        final int[] now = {23 * 60};
        RecordingRenderer r = new RecordingRenderer();
        Slideshow show = new Slideshow(s, set, r, () -> now[0]);
        show.start();
        eq(false, r.screen);
        check(!show.isAwake(), "asleep at 23:00");
        show.command("wake", null);
        check(show.isAwake(), "manual wake");
        now[0] = 3 * 60;
        invokeCheckSleep(show);
        check(show.isAwake(), "manual wake holds inside the same window");
        now[0] = 7 * 60;
        invokeCheckSleep(show);
        check(show.isAwake(), "awake after window");
        now[0] = 22 * 60;
        invokeCheckSleep(show);
        check(!show.isAwake(), "asleep at next window start");
        show.stop();
    }

    static void invokeCheckSleep(Slideshow s) throws Exception {
        java.lang.reflect.Method m = Slideshow.class.getDeclaredMethod("checkSleep");
        m.setAccessible(true);
        m.invoke(s);
    }

    static void slideshowCommands() throws Exception {
        File dir = tempDir();
        PhotoStore s = new PhotoStore(dir, FAKE_INSPECTOR);
        FrameConfig c = new FrameConfig(new File(dir, "config.json"));
        RecordingRenderer r = new RecordingRenderer();
        Slideshow show = new Slideshow(s, c.settings(), r, () -> 12 * 60);
        s.addListener(show);
        show.start();
        eq("(empty)", r.shown.get(r.shown.size() - 1));
        s.add(JPEG, "a");
        s.add(JPEG, "b");
        s.add(JPEG, "c");
        eq("a", show.currentPhotoId());
        show.command("next", null);
        eq("b", show.currentPhotoId());
        show.command("previous", null);
        show.command("previous", null);
        eq("c", show.currentPhotoId());
        show.command("show", "b");
        eq("b", show.currentPhotoId());
        s.delete("b");
        eq("c", show.currentPhotoId());
        try {
            show.command("dance", null);
            throw new AssertionError("unknown action accepted");
        } catch (HttpServer.HttpError e) {
            eq(400, e.status);
        }
        show.stop();
    }

    // ---- HTTP API ----

    static final class Resp {
        int status;
        String body;
        Map<String, Object> json() { return Json.parseObject(body); }
    }

    static final java.net.http.HttpClient HTTP = java.net.http.HttpClient.newHttpClient();

    static Resp call(int port, String method, String path, String token, String contentType, byte[] body,
                     String... headers) throws IOException {
        java.net.http.HttpRequest.Builder b = java.net.http.HttpRequest.newBuilder(
                java.net.URI.create("http://127.0.0.1:" + port + path));
        b.method(method, body == null ? java.net.http.HttpRequest.BodyPublishers.noBody()
                : java.net.http.HttpRequest.BodyPublishers.ofByteArray(body));
        if (contentType != null) b.header("Content-Type", contentType);
        if (token != null) b.header("Authorization", "Bearer " + token);
        for (int i = 0; i + 1 < headers.length; i += 2) b.header(headers[i], headers[i + 1]);
        try {
            java.net.http.HttpResponse<String> res = HTTP.send(b.build(), java.net.http.HttpResponse.BodyHandlers.ofString());
            Resp r = new Resp();
            r.status = res.statusCode();
            r.body = res.body();
            return r;
        } catch (InterruptedException e) {
            throw new IOException(e);
        }
    }

    static Resp json(int port, String method, String path, String token, Object body) throws IOException {
        return call(port, method, path, token, "application/json", Json.write(body).getBytes("UTF-8"));
    }

    static class FakeWifi implements Provisioning.WifiController {
        volatile String ssid;
        volatile boolean saved;
        volatile int hotspotStarts;
        volatile boolean hotspotUp;

        public String connectedSsid() { return ssid; }
        public boolean hasSavedNetwork() { return saved; }
        public List<Provisioning.Network> lastScan() { return Arrays.asList(new Provisioning.Network("Home", 4, true)); }
        public void scan() {}
        public void startHotspot(String s, String p) { hotspotStarts++; hotspotUp = true; }
        public void stopHotspot() { hotspotUp = false; }
        public void connect(String s, String password, Provisioning.ConnectCallback cb) {
            if ("good-password".equals(password)) {
                ssid = s;
                saved = true;
                cb.onResult(true, null);
            } else {
                cb.onResult(false, "Wrong password");
            }
        }
    }

    static final HttpServer.Log QUIET = new HttpServer.Log() {
        public void info(String m) {}
        public void error(String m, Throwable t) { System.out.println("log error: " + m + " " + t); }
    };

    static Frame newFrame(FakeWifi wifi) throws Exception {
        Frame f = new Frame(tempDir(), wifi, FAKE_INSPECTOR, new Frame.Info("test", "0", 1280, 800), QUIET);
        setHandoff(f.provisioning, 10);
        f.start(0);
        return f;
    }

    static void setHandoff(Provisioning p, long ms) throws Exception {
        java.lang.reflect.Field fld = Provisioning.class.getDeclaredField("handoffDelayMs");
        fld.setAccessible(true);
        fld.setLong(p, ms);
    }

    static void api() throws Exception {
        Frame f = newFrame(new FakeWifi());
        int port = f.port();
        try {
            Resp info = call(port, "GET", "/api/info", null, null, null);
            eq(200, info.status);
            eq(false, info.json().get("paired"));
            eq("setup", info.json().get("mode"));

            eq(401, call(port, "GET", "/api/photos", null, null, null).status);
            eq(401, json(port, "POST", "/api/pair", null, Json.obj("code", "00000000")).status);

            Resp pair = json(port, "POST", "/api/pair", null, Json.obj("code", f.config.code(), "deviceName", "Test"));
            eq(201, pair.status);
            String token = (String) pair.json().get("token");
            check(token.length() == 64, "token length");
            eq(401, call(port, "GET", "/api/photos", "nope", null, null).status);

            Resp up = call(port, "POST", "/api/photos?show=1", token, "image/jpeg", JPEG, "X-Photo-Id", "p1");
            eq(201, up.status);
            eq("p1", up.json().get("id"));
            eq(201, call(port, "POST", "/api/photos", token, "image/jpeg", JPEG, "X-Photo-Id", "p2").status);
            eq(415, call(port, "POST", "/api/photos", token, "image/png", new byte[] {1, 2, 3, 4}).status);

            Resp list = call(port, "GET", "/api/photos", token, null, null);
            eq(2, ((List<?>) list.json().get("photos")).size());
            Resp img = call(port, "GET", "/api/photos/p1", token, null, null);
            eq(200, img.status);
            eq(200, call(port, "GET", "/api/photos/p1/thumb", token, null, null).status);
            eq(404, call(port, "GET", "/api/photos/nope", token, null, null).status);

            eq(204, json(port, "PUT", "/api/photos/order", token, Json.obj("ids", Arrays.asList("p2", "p1"))).status);
            eq(409, json(port, "PUT", "/api/photos/order", token, Json.obj("ids", Arrays.asList("p2"))).status);

            Resp set = json(port, "PATCH", "/api/settings", token, Json.obj("intervalSeconds", 15L, "name", "Kitchen"));
            eq(200, set.status);
            eq(15L, set.json().get("intervalSeconds"));
            eq(400, json(port, "PATCH", "/api/settings", token, Json.obj("fit", "stretch")).status);
            eq("Kitchen", call(port, "GET", "/api/info", null, null, null).json().get("name"));

            eq(409, json(port, "POST", "/api/display", token, Json.obj("action", "next")).status); // no screen attached

            eq(204, call(port, "DELETE", "/api/photos/p1", token, null, null).status);
            eq(404, call(port, "DELETE", "/api/photos/p1", token, null, null).status);
            eq(405, call(port, "DELETE", "/api/info", token, null, null).status);
            eq(404, call(port, "GET", "/nope", token, null, null).status);
            eq(400, call(port, "PATCH", "/api/settings", token, "application/json", "not json".getBytes()).status);
        } finally {
            f.stop();
        }
    }

    static void pairingLockout() throws Exception {
        Frame f = newFrame(new FakeWifi());
        try {
            for (int i = 0; i < 5; i++) eq(401, json(f.port(), "POST", "/api/pair", null, Json.obj("code", "11111111")).status);
            Resp locked = json(f.port(), "POST", "/api/pair", null, Json.obj("code", f.config.code()));
            eq(429, locked.status);
        } finally {
            f.stop();
        }
    }

    static void provisioning() throws Exception {
        FakeWifi wifi = new FakeWifi();
        Frame f = newFrame(wifi);
        int port = f.port();
        try {
            eq(Provisioning.Mode.SETUP, f.provisioning.mode());
            check(wifi.hotspotUp, "hotspot up in setup");
            String token = (String) json(port, "POST", "/api/pair", null, Json.obj("code", f.config.code())).json().get("token");

            eq(1, ((List<?>) call(port, "GET", "/api/wifi/networks", token, null, null).json().get("networks")).size());
            eq(400, json(port, "POST", "/api/wifi", token, Json.obj("ssid", "Home", "password", "short")).status);

            Resp bad = json(port, "POST", "/api/wifi", token, Json.obj("ssid", "Home", "password", "wrong-password"));
            eq(202, bad.status);
            eq("connecting", bad.json().get("mode"));
            waitFor(() -> f.provisioning.mode() == Provisioning.Mode.SETUP);
            eq("Wrong password", f.provisioning.lastError());
            check(wifi.hotspotUp, "hotspot back up after failure");
            eq("Wrong password", call(port, "GET", "/api/status", token, null, null).json().get("lastError"));

            eq(202, json(port, "POST", "/api/wifi", token, Json.obj("ssid", "Home", "password", "good-password")).status);
            waitFor(() -> f.provisioning.mode() == Provisioning.Mode.ONLINE);
            check(!wifi.hotspotUp, "hotspot down when online");
            Map<String, Object> status = call(port, "GET", "/api/status", token, null, null).json();
            eq("online", status.get("mode"));
            eq("Home", status.get("ssid"));
        } finally {
            f.stop();
        }

        // A frame that boots already on Wi-Fi goes straight online without a hotspot.
        FakeWifi online = new FakeWifi();
        online.ssid = "Home";
        online.saved = true;
        Frame g = newFrame(online);
        try {
            eq(Provisioning.Mode.ONLINE, g.provisioning.mode());
            eq(0, online.hotspotStarts);
        } finally {
            g.stop();
        }
    }

    static void savedRetry() throws Exception {
        final FakeWifi wifi = new FakeWifi() {
            @Override
            public void stopHotspot() {
                super.stopHotspot();
                if (routerUp) ssid = "Home"; // Android rejoins the saved network once the client is on
            }
        };
        wifi.saved = true;
        Frame f = new Frame(tempDir(), wifi, FAKE_INSPECTOR, new Frame.Info("test", "0", 1280, 800), QUIET);
        setLong(f.provisioning, "bootGraceMs", 20);
        setLong(f.provisioning, "savedRetryMs", 50);
        setLong(f.provisioning, "savedRetryWaitMs", 50);
        setLong(f.provisioning, "phoneActiveMs", 0);
        f.start(0);
        try {
            waitFor(() -> f.provisioning.mode() == Provisioning.Mode.SETUP);
            int starts = wifi.hotspotStarts;
            waitFor(() -> wifi.hotspotStarts > starts); // retried, router still down, hotspot back
            eq(Provisioning.Mode.SETUP, f.provisioning.mode());
            routerUp = true;
            waitFor(() -> f.provisioning.mode() == Provisioning.Mode.ONLINE);
            check(!wifi.hotspotUp, "hotspot down once back online");
        } finally {
            routerUp = false;
            f.stop();
        }
    }

    static volatile boolean routerUp;

    static void setLong(Provisioning p, String field, long v) throws Exception {
        java.lang.reflect.Field fld = Provisioning.class.getDeclaredField(field);
        fld.setAccessible(true);
        fld.setLong(p, v);
    }

    interface Cond { boolean ok(); }

    static void waitFor(Cond c) throws InterruptedException {
        long end = System.currentTimeMillis() + 3000;
        while (!c.ok()) {
            if (System.currentTimeMillis() > end) throw new AssertionError("timed out waiting");
            Thread.sleep(10);
        }
    }
}
