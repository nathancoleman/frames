package com.nathancoleman.frames.core;

import java.io.File;
import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.regex.Pattern;

/**
 * The frame's identity, slideshow settings, pairing code and paired phones, kept in config.json.
 * Tokens are stored as SHA-256 hashes, so a copy of the file does not let anyone in.
 */
public final class FrameConfig {
    public static final int MIN_INTERVAL = 5;
    public static final int MAX_INTERVAL = 24 * 60 * 60;
    private static final Pattern TIME = Pattern.compile("^([01][0-9]|2[0-3]):[0-5][0-9]$");

    public static final class Settings {
        public String name = "Photo Frame";
        public int intervalSeconds = 30;
        public boolean shuffle = false;
        /** "fill" crops to the screen, "fit" shows the whole photo on a blurred background. */
        public String fit = "fill";
        /** "HH:mm" local time to turn the screen off and on again, or null for always on. */
        public String sleepStart = null;
        public String sleepEnd = null;

        public Map<String, Object> toJson() {
            return Json.obj("name", name, "intervalSeconds", intervalSeconds, "shuffle", shuffle, "fit", fit,
                    "sleepStart", sleepStart, "sleepEnd", sleepEnd);
        }

        Settings copy() {
            Settings s = new Settings();
            s.name = name;
            s.intervalSeconds = intervalSeconds;
            s.shuffle = shuffle;
            s.fit = fit;
            s.sleepStart = sleepStart;
            s.sleepEnd = sleepEnd;
            return s;
        }
    }

    private static final class Device {
        String tokenHash;
        String label;
        long pairedAt;
    }

    private final File file;
    private String id;
    private String code;
    private Settings settings = new Settings();
    private final List<Device> devices = new ArrayList<>();

    public FrameConfig(File file) throws IOException {
        this.file = file;
        load();
    }

    @SuppressWarnings("unchecked")
    private void load() throws IOException {
        Object raw = Files2.readJson(file);
        if (raw instanceof Map) {
            Map<String, Object> m = (Map<String, Object>) raw;
            id = Json.str(m, "id");
            code = Json.str(m, "code");
            Object s = m.get("settings");
            if (s instanceof Map) {
                Settings parsed = new Settings();
                try {
                    apply(parsed, (Map<String, Object>) s);
                    settings = parsed;
                } catch (IllegalArgumentException ignored) {
                    // keep defaults rather than refuse to boot
                }
            }
            Object d = m.get("devices");
            if (d instanceof List) {
                for (Object o : (List<Object>) d) {
                    if (!(o instanceof Map)) continue;
                    Map<String, Object> dm = (Map<String, Object>) o;
                    Device dev = new Device();
                    dev.tokenHash = Json.str(dm, "tokenHash");
                    dev.label = Json.str(dm, "label");
                    Long at = Json.num(dm, "pairedAt");
                    dev.pairedAt = at == null ? 0 : at;
                    if (dev.tokenHash != null) devices.add(dev);
                }
            }
        }
        boolean dirty = false;
        if (id == null || id.length() < 8) {
            id = Files2.randomHex(6);
            dirty = true;
        }
        if (code == null || code.length() != 8) {
            code = Files2.randomDigits(8);
            dirty = true;
        }
        if (dirty) save();
    }

    private void save() throws IOException {
        List<Object> devs = new ArrayList<>();
        for (Device d : devices) devs.add(Json.obj("tokenHash", d.tokenHash, "label", d.label, "pairedAt", d.pairedAt));
        Files2.writeJson(file, Json.obj("id", id, "code", code, "settings", settings.toJson(), "devices", devs));
    }

    public synchronized String id() {
        return id;
    }

    /** Eight digits: shown on the frame, used to pair and as the setup hotspot's WPA2 passphrase. */
    public synchronized String code() {
        return code;
    }

    public synchronized void rotateCode() throws IOException {
        code = Files2.randomDigits(8);
        save();
    }

    /** The setup hotspot's name, e.g. "Frame-3F9A". */
    public synchronized String hotspotSsid() {
        return "Frame-" + id.substring(id.length() - 4).toUpperCase();
    }

    public synchronized Settings settings() {
        return settings.copy();
    }

    /** Validates and applies a partial update; unknown keys are ignored. */
    public synchronized Settings updateSettings(Map<String, Object> patch) throws IOException {
        Settings next = settings.copy();
        apply(next, patch);
        settings = next;
        save();
        return settings.copy();
    }

    private static void apply(Settings s, Map<String, Object> m) {
        if (m.containsKey("name")) {
            String name = Json.str(m, "name");
            if (name == null || name.trim().isEmpty() || name.length() > 40) {
                throw new IllegalArgumentException("name must be 1–40 characters");
            }
            s.name = name.trim();
        }
        if (m.containsKey("intervalSeconds")) {
            Long v = Json.num(m, "intervalSeconds");
            if (v == null || v < MIN_INTERVAL || v > MAX_INTERVAL) {
                throw new IllegalArgumentException("intervalSeconds must be " + MIN_INTERVAL + "–" + MAX_INTERVAL);
            }
            s.intervalSeconds = v.intValue();
        }
        if (m.containsKey("shuffle")) {
            Boolean v = Json.bool(m, "shuffle");
            if (v == null) throw new IllegalArgumentException("shuffle must be true or false");
            s.shuffle = v;
        }
        if (m.containsKey("fit")) {
            String v = Json.str(m, "fit");
            if (!"fill".equals(v) && !"fit".equals(v)) throw new IllegalArgumentException("fit must be fill or fit");
            s.fit = v;
        }
        if (m.containsKey("sleepStart") || m.containsKey("sleepEnd")) {
            String a = m.containsKey("sleepStart") ? Json.str(m, "sleepStart") : s.sleepStart;
            String b = m.containsKey("sleepEnd") ? Json.str(m, "sleepEnd") : s.sleepEnd;
            if ((a == null) != (b == null)) throw new IllegalArgumentException("Set both sleepStart and sleepEnd, or neither");
            if (a != null && (!TIME.matcher(a).matches() || !TIME.matcher(b).matches())) {
                throw new IllegalArgumentException("Sleep times must be HH:mm");
            }
            s.sleepStart = a;
            s.sleepEnd = b;
        }
    }

    /** Returns a new bearer token for a phone; only its hash is kept. */
    public synchronized String addDevice(String label) throws IOException {
        String token = Files2.randomHex(32);
        Device d = new Device();
        d.tokenHash = Files2.sha256(token);
        d.label = label == null ? "Phone" : label.substring(0, Math.min(60, label.length()));
        d.pairedAt = System.currentTimeMillis();
        devices.add(d);
        save();
        return token;
    }

    public synchronized boolean isValidToken(String token) {
        if (token == null || token.isEmpty()) return false;
        String hash = Files2.sha256(token);
        boolean ok = false;
        for (Device d : devices) ok |= Files2.safeEquals(d.tokenHash, hash);
        return ok;
    }

    public synchronized boolean hasDevices() {
        return !devices.isEmpty();
    }

    /** Factory reset of pairing: forgets every phone and issues a new code. */
    public synchronized void forgetDevices() throws IOException {
        devices.clear();
        code = Files2.randomDigits(8);
        save();
    }
}
