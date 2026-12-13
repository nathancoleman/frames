package com.nathancoleman.frames.core;

import com.nathancoleman.frames.core.HttpServer.HttpError;
import com.nathancoleman.frames.core.HttpServer.Request;
import com.nathancoleman.frames.core.HttpServer.Response;

import java.io.File;
import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;

/**
 * Everything the frame does apart from drawing: config, photos, Wi-Fi setup and the HTTP API.
 * The Android app and the desktop dev server both build one of these. See docs/api.md.
 */
public final class Frame {
    public static final int API_VERSION = 1;
    public static final int DEFAULT_PORT = 8080;
    public static final String SERVICE_TYPE = "_frame._tcp";
    public static final long MAX_UPLOAD_BYTES = 25L * 1024 * 1024;

    /** What the screen does; the Android activity implements it. */
    public interface Display {
        /** action: next, previous, show (needs photoId), sleep, wake. */
        void command(String action, String photoId) throws HttpError;

        String currentPhotoId();

        boolean isAwake();
    }

    public static final class Info {
        public final String model;
        public final String version;
        public final int screenWidth;
        public final int screenHeight;

        public Info(String model, String version, int screenWidth, int screenHeight) {
            this.model = model;
            this.version = version;
            this.screenWidth = screenWidth;
            this.screenHeight = screenHeight;
        }
    }

    public final FrameConfig config;
    public final PhotoStore photos;
    public final Provisioning provisioning;
    private final HttpServer server;
    private final Info info;
    private final ScheduledExecutorService scheduler;
    private volatile Display display = NO_DISPLAY;

    // Pairing brute-force guard: the code is 8 digits, and failures lock pairing out with backoff.
    private int failedPairs;
    private long pairLockedUntil;

    public Frame(File dataDir, Provisioning.WifiController wifi, PhotoStore.ImageInspector inspector, Info info,
                 HttpServer.Log log) throws IOException {
        this.info = info;
        this.config = new FrameConfig(new File(dataDir, "config.json"));
        this.photos = new PhotoStore(dataDir, inspector);
        this.scheduler = Executors.newSingleThreadScheduledExecutor();
        this.provisioning = new Provisioning(wifi, config, scheduler, log);
        this.server = new HttpServer(routes(), MAX_UPLOAD_BYTES, log);
    }

    public void setDisplay(Display d) {
        display = d == null ? NO_DISPLAY : d;
    }

    public void start(int port) throws IOException {
        server.start(port);
        provisioning.start();
    }

    public int port() {
        return server.port();
    }

    public void stop() {
        server.stop();
        scheduler.shutdownNow();
    }

    HttpServer.Handler routes() {
        HttpServer.Router r = new HttpServer.Router();
        r.add("GET", "/api/info", new HttpServer.Handler() {
            public Response handle(Request req) {
                return Response.json(infoJson());
            }
        });
        r.add("POST", "/api/pair", new HttpServer.Handler() {
            public Response handle(Request req) throws Exception {
                return pair(req);
            }
        });
        r.add("GET", "/api/status", authed(new HttpServer.Handler() {
            public Response handle(Request req) {
                Map<String, Object> s = provisioning.statusJson();
                s.put("currentPhotoId", display.currentPhotoId());
                s.put("awake", display.isAwake());
                s.put("photoCount", photos.list().size());
                return Response.json(s);
            }
        }));
        r.add("GET", "/api/wifi/networks", authed(new HttpServer.Handler() {
            public Response handle(Request req) {
                return Response.json(Json.obj("networks", provisioning.networksJson()));
            }
        }));
        r.add("POST", "/api/wifi", authed(new HttpServer.Handler() {
            public Response handle(Request req) throws Exception {
                Map<String, Object> body = req.json();
                provisioning.submit(Json.str(body, "ssid"), Json.str(body, "password"));
                return Response.json(202, provisioning.statusJson());
            }
        }));
        r.add("GET", "/api/photos", authed(new HttpServer.Handler() {
            public Response handle(Request req) {
                List<Object> out = new ArrayList<>();
                for (PhotoStore.Photo p : photos.list()) out.add(p.toJson());
                return Response.json(Json.obj("photos", out));
            }
        }));
        r.add("POST", "/api/photos", authed(new HttpServer.Handler() {
            public Response handle(Request req) throws Exception {
                PhotoStore.Photo p = photos.add(req.body, req.header("x-photo-id"));
                // ?show=1 puts it on screen right away, so the sender sees it land.
                if ("1".equals(req.query.get("show"))) {
                    try {
                        display.command("show", p.id);
                    } catch (HttpError ignored) {
                        // no screen (dev server without a window): the upload still succeeded
                    }
                }
                return Response.json(201, p.toJson());
            }
        }));
        r.add("PUT", "/api/photos/order", authed(new HttpServer.Handler() {
            public Response handle(Request req) throws Exception {
                Object ids = req.json().get("ids");
                if (!(ids instanceof List)) throw new HttpError(400, "ids must be an array");
                List<String> list = new ArrayList<>();
                for (Object o : (List<?>) ids) {
                    if (!(o instanceof String)) throw new HttpError(400, "ids must be strings");
                    list.add((String) o);
                }
                photos.reorder(list);
                return Response.empty();
            }
        }));
        r.add("GET", "/api/photos/{id}", authed(new HttpServer.Handler() {
            public Response handle(Request req) throws Exception {
                return jpeg(photos.file(existing(req.params.get("id"))));
            }
        }));
        r.add("GET", "/api/photos/{id}/thumb", authed(new HttpServer.Handler() {
            public Response handle(Request req) throws Exception {
                String id = existing(req.params.get("id"));
                File t = photos.thumb(id);
                return jpeg(t.isFile() ? t : photos.file(id));
            }
        }));
        r.add("DELETE", "/api/photos/{id}", authed(new HttpServer.Handler() {
            public Response handle(Request req) throws Exception {
                if (!photos.delete(req.params.get("id"))) throw new HttpError(404, "No such photo");
                return Response.empty();
            }
        }));
        r.add("GET", "/api/settings", authed(new HttpServer.Handler() {
            public Response handle(Request req) {
                return Response.json(config.settings().toJson());
            }
        }));
        r.add("PATCH", "/api/settings", authed(new HttpServer.Handler() {
            public Response handle(Request req) throws Exception {
                try {
                    FrameConfig.Settings s = config.updateSettings(req.json());
                    for (SettingsListener l : settingsListeners) l.onSettingsChanged(s);
                    return Response.json(s.toJson());
                } catch (IllegalArgumentException e) {
                    throw new HttpError(400, e.getMessage());
                }
            }
        }));
        r.add("POST", "/api/display", authed(new HttpServer.Handler() {
            public Response handle(Request req) throws Exception {
                Map<String, Object> body = req.json();
                String action = Json.str(body, "action");
                if (action == null) throw new HttpError(400, "action is required");
                String id = Json.str(body, "photoId");
                if ("show".equals(action)) existing(id);
                display.command(action, id);
                return Response.json(Json.obj("currentPhotoId", display.currentPhotoId(), "awake", display.isAwake()));
            }
        }));
        return r;
    }

    public interface SettingsListener {
        void onSettingsChanged(FrameConfig.Settings s);
    }

    private final List<SettingsListener> settingsListeners = new java.util.concurrent.CopyOnWriteArrayList<>();

    public void addSettingsListener(SettingsListener l) {
        settingsListeners.add(l);
    }

    public Map<String, Object> infoJson() {
        return Json.obj(
                "id", config.id(),
                "name", config.settings().name,
                "apiVersion", API_VERSION,
                "version", info.version,
                "model", info.model,
                "screen", Json.obj("width", info.screenWidth, "height", info.screenHeight),
                "mode", provisioning.mode().name().toLowerCase(),
                "paired", config.hasDevices());
    }

    private Response pair(Request req) throws Exception {
        provisioning.notePhoneActivity();
        long now = System.currentTimeMillis();
        synchronized (this) {
            if (now < pairLockedUntil) {
                Response r = Response.error(429, "Too many wrong codes; try again shortly");
                r.headers.put("Retry-After", String.valueOf((pairLockedUntil - now + 999) / 1000));
                return r;
            }
        }
        Map<String, Object> body = req.json();
        String code = Json.str(body, "code");
        if (!Files2.safeEquals(code, config.code())) {
            synchronized (this) {
                failedPairs++;
                if (failedPairs >= 5) {
                    long lock = Math.min(5 * 60 * 1000L, 30000L << Math.min(4, failedPairs - 5));
                    pairLockedUntil = now + lock;
                }
            }
            throw new HttpError(401, "Wrong code");
        }
        synchronized (this) {
            failedPairs = 0;
        }
        String token = config.addDevice(Json.str(body, "deviceName"));
        return Response.json(201, Json.obj("token", token, "frame", infoJson()));
    }

    private HttpServer.Handler authed(final HttpServer.Handler h) {
        return new HttpServer.Handler() {
            public Response handle(Request req) throws Exception {
                provisioning.notePhoneActivity();
                String auth = req.header("authorization");
                String token = auth != null && auth.startsWith("Bearer ") ? auth.substring(7).trim() : null;
                if (!config.isValidToken(token)) throw new HttpError(401, "Pair with this frame first");
                return h.handle(req);
            }
        };
    }

    private String existing(String id) throws HttpError {
        if (!PhotoStore.isValidId(id) || photos.get(id) == null) throw new HttpError(404, "No such photo");
        return id;
    }

    private static Response jpeg(File f) throws IOException, HttpError {
        if (!f.isFile()) throw new HttpError(404, "No such photo");
        Response r = Response.bytes("image/jpeg", Files2.read(f));
        r.headers.put("Cache-Control", "private, max-age=31536000, immutable");
        return r;
    }

    private static final Display NO_DISPLAY = new Display() {
        public void command(String action, String photoId) throws HttpError {
            throw new HttpError(409, "The screen isn't running");
        }

        public String currentPhotoId() {
            return null;
        }

        public boolean isAwake() {
            return false;
        }
    };
}
