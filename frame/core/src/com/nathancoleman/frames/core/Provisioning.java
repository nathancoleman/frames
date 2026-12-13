package com.nathancoleman.frames.core;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.TimeUnit;

/**
 * Wi-Fi setup state machine.
 *
 * <pre>
 *   boot ── connected ─────────────────────────────▶ ONLINE
 *     │ └─ saved network, waits up to bootGrace ──▶ ONLINE, or SETUP
 *     └─ nothing saved ───────────────────────────▶ SETUP (hotspot on, code on screen)
 *   SETUP ── phone sends credentials ─▶ CONNECTING ── joined ─▶ ONLINE
 *                                          └── failed ─▶ SETUP with lastError
 *   ONLINE ── offline for offlineGrace ─▶ SETUP (phone can send new credentials)
 * </pre>
 *
 * The hotspot and the Wi-Fi client can't run at once on these chips, so the frame drops the
 * hotspot to try the network. The phone then looks for the frame on the home network; if it
 * isn't there, the phone rejoins the hotspot and reads lastError from /api/status.
 */
public final class Provisioning {
    public enum Mode { STARTING, SETUP, CONNECTING, ONLINE }

    public static final class Network {
        public final String ssid;
        public final int signal; // 0–4 bars
        public final boolean secure;

        public Network(String ssid, int signal, boolean secure) {
            this.ssid = ssid;
            this.signal = signal;
            this.secure = secure;
        }

        public Map<String, Object> toJson() {
            return Json.obj("ssid", ssid, "signal", signal, "secure", secure);
        }
    }

    public interface ConnectCallback {
        void onResult(boolean ok, String error);
    }

    /** Platform Wi-Fi control. Android does it with WifiManager; the dev server fakes it. */
    public interface WifiController {
        /** The SSID currently joined as a client, or null. */
        String connectedSsid();

        boolean hasSavedNetwork();

        /** Networks seen by the last scan. Scans can't run while the hotspot is on, so cache them. */
        List<Network> lastScan();

        void scan();

        void startHotspot(String ssid, String passphrase) throws Exception;

        void stopHotspot();

        /** Saves the network and joins it; calls back once with the outcome (callback must time out). */
        void connect(String ssid, String password, ConnectCallback callback);
    }

    public interface Listener {
        void onProvisioningChanged(Provisioning p);
    }

    private final WifiController wifi;
    private final FrameConfig config;
    private final ScheduledExecutorService scheduler;
    private final HttpServer.Log log;
    private final List<Listener> listeners = new CopyOnWriteArrayList<>();
    private Mode mode = Mode.STARTING;
    private String lastError;
    private String pendingSsid;
    private ScheduledFuture<?> offlineTimer;
    long bootGraceMs = 45000;
    long offlineGraceMs = 3 * 60 * 1000;
    long handoffDelayMs = 1500;
    /** In setup with a saved network, retry it this often (the router may just be slow to boot). */
    long savedRetryMs = 5 * 60 * 1000;
    /** How long a retry waits for the saved network before putting the hotspot back. */
    long savedRetryWaitMs = 30000;
    /** Don't retry while a phone is mid-setup: skip if it made a request this recently. */
    long phoneActiveMs = 3 * 60 * 1000;
    private ScheduledFuture<?> retryTimer;
    private volatile long lastPhoneActivity;

    public Provisioning(WifiController wifi, FrameConfig config, ScheduledExecutorService scheduler, HttpServer.Log log) {
        this.wifi = wifi;
        this.config = config;
        this.scheduler = scheduler;
        this.log = log;
    }

    public void addListener(Listener l) {
        listeners.add(l);
    }

    public synchronized Mode mode() {
        return mode;
    }

    public synchronized String lastError() {
        return lastError;
    }

    public void start() {
        wifi.scan();
        if (wifi.connectedSsid() != null) {
            setMode(Mode.ONLINE, null);
        } else if (wifi.hasSavedNetwork()) {
            log.info("Waiting for saved Wi-Fi");
            scheduler.schedule(new Runnable() {
                @Override
                public void run() {
                    if (mode() == Mode.STARTING && wifi.connectedSsid() == null) enterSetup("Couldn't reach the saved Wi-Fi network");
                }
            }, bootGraceMs, TimeUnit.MILLISECONDS);
        } else {
            enterSetup(null);
        }
    }

    /** Called by the platform when Wi-Fi connectivity changes. */
    public void onConnectivityChanged() {
        boolean connected = wifi.connectedSsid() != null;
        synchronized (this) {
            if (connected && (mode == Mode.STARTING || mode == Mode.ONLINE)) {
                cancelOfflineTimer();
                if (mode == Mode.STARTING) setMode(Mode.ONLINE, null);
                return;
            }
            if (!connected && mode == Mode.ONLINE && offlineTimer == null) {
                offlineTimer = scheduler.schedule(new Runnable() {
                    @Override
                    public void run() {
                        synchronized (Provisioning.this) {
                            offlineTimer = null;
                        }
                        if (mode() == Mode.ONLINE && wifi.connectedSsid() == null) enterSetup("Lost the Wi-Fi connection");
                    }
                }, offlineGraceMs, TimeUnit.MILLISECONDS);
            }
        }
        notifyListeners();
    }

    /**
     * Accepts credentials from a paired phone. Replies before the hotspot drops, so the phone
     * gets an answer, then tries the network after a short delay.
     */
    public synchronized void submit(final String ssid, final String password) throws HttpServer.HttpError {
        if (ssid == null || ssid.isEmpty() || ssid.length() > 32) throw new HttpServer.HttpError(400, "ssid must be 1–32 characters");
        if (password != null && !password.isEmpty() && (password.length() < 8 || password.length() > 63)) {
            throw new HttpServer.HttpError(400, "Wi-Fi passwords are 8–63 characters");
        }
        if (mode == Mode.CONNECTING) throw new HttpServer.HttpError(409, "Already connecting to " + pendingSsid);
        pendingSsid = ssid;
        cancelOfflineTimer();
        setMode(Mode.CONNECTING, null);
        scheduler.schedule(new Runnable() {
            @Override
            public void run() {
                wifi.stopHotspot();
                log.info("Joining " + ssid);
                wifi.connect(ssid, password, new ConnectCallback() {
                    @Override
                    public void onResult(boolean ok, String error) {
                        if (ok) {
                            log.info("Joined " + ssid);
                            setMode(Mode.ONLINE, null);
                        } else {
                            enterSetup(error == null ? "Couldn't join " + ssid : error);
                        }
                    }
                });
            }
        }, handoffDelayMs, TimeUnit.MILLISECONDS);
    }

    /** Frame calls this on every phone request, so retries don't pull the hotspot from under it. */
    public void notePhoneActivity() {
        lastPhoneActivity = System.currentTimeMillis();
    }

    private synchronized void scheduleSavedRetry() {
        if (retryTimer != null) retryTimer.cancel(false);
        retryTimer = null;
        if (!wifi.hasSavedNetwork()) return;
        retryTimer = scheduler.schedule(new Runnable() {
            @Override
            public void run() {
                retrySaved();
            }
        }, savedRetryMs, TimeUnit.MILLISECONDS);
    }

    private void retrySaved() {
        if (mode() != Mode.SETUP) return;
        if (System.currentTimeMillis() - lastPhoneActivity < phoneActiveMs) {
            scheduleSavedRetry();
            return;
        }
        log.info("Retrying the saved Wi-Fi network");
        wifi.stopHotspot(); // turns the Wi-Fi client back on; Android rejoins saved networks itself
        long deadline = System.currentTimeMillis() + savedRetryWaitMs;
        while (System.currentTimeMillis() < deadline) {
            if (wifi.connectedSsid() != null) {
                setMode(Mode.ONLINE, null);
                return;
            }
            try {
                Thread.sleep(500);
            } catch (InterruptedException e) {
                return;
            }
        }
        if (mode() == Mode.SETUP) enterSetup(lastError());
    }

    /** Puts the frame back into setup, e.g. from the on-frame menu. */
    public void forceSetup() {
        enterSetup(null);
    }

    private void enterSetup(String error) {
        if (error != null) log.info("Setup mode: " + error);
        wifi.scan();
        try {
            wifi.startHotspot(config.hotspotSsid(), config.code());
        } catch (Exception e) {
            log.error("Hotspot failed to start", e);
            error = (error == null ? "" : error + ". ") + "The setup hotspot didn't start; set Wi-Fi up on the frame's screen.";
        }
        setMode(Mode.SETUP, error);
        scheduleSavedRetry();
    }

    private void cancelOfflineTimer() {
        if (offlineTimer != null) {
            offlineTimer.cancel(false);
            offlineTimer = null;
        }
    }

    private void setMode(Mode next, String error) {
        synchronized (this) {
            mode = next;
            lastError = error;
            if (next != Mode.CONNECTING) pendingSsid = null;
        }
        notifyListeners();
    }

    private void notifyListeners() {
        for (Listener l : listeners) l.onProvisioningChanged(this);
    }

    public Map<String, Object> statusJson() {
        synchronized (this) {
            return Json.obj(
                    "mode", mode.name().toLowerCase(),
                    "ssid", wifi.connectedSsid(),
                    "pendingSsid", pendingSsid,
                    "lastError", lastError,
                    "hotspot", mode == Mode.SETUP ? config.hotspotSsid() : null);
        }
    }

    public List<Object> networksJson() {
        List<Object> out = new ArrayList<>();
        for (Network n : wifi.lastScan()) out.add(n.toJson());
        return out;
    }
}
