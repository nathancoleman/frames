package com.nathancoleman.frames.dev;

import com.nathancoleman.frames.core.Frame;
import com.nathancoleman.frames.core.HttpServer;
import com.nathancoleman.frames.core.PhotoStore;
import com.nathancoleman.frames.core.Provisioning;
import com.nathancoleman.frames.core.Slideshow;

import javax.imageio.ImageIO;
import java.awt.Graphics2D;
import java.awt.RenderingHints;
import java.awt.image.BufferedImage;
import java.io.File;
import java.io.IOException;
import java.util.Arrays;
import java.util.List;

/**
 * A stand-in frame on the Mac, running the same core as the Android app, so the iOS app can be
 * built and tested before the hardware arrives. Advertises itself over Bonjour with dns-sd.
 *
 *   frame/dev-frame.sh                 # first run: setup mode, prints the pairing code
 *   frame/dev-frame.sh --online        # pretend Wi-Fi is already set up
 *
 * Wi-Fi is simulated: any network joins, except one named "fail", which fails like a wrong password.
 */
public final class DevFrame {
    public static void main(String[] args) throws Exception {
        List<String> a = Arrays.asList(args);
        File data = new File(arg(a, "--data", "devdata"));
        int port = Integer.parseInt(arg(a, "--port", String.valueOf(Frame.DEFAULT_PORT)));
        HttpServer.Log log = new HttpServer.Log() {
            public void info(String m) { System.out.println("[frame] " + m); }
            public void error(String m, Throwable t) { System.out.println("[frame] ERROR " + m + ": " + t); }
        };
        FakeWifi wifi = new FakeWifi(a.contains("--online"), log);
        final Frame frame = new Frame(data, wifi, new AwtInspector(),
                new Frame.Info("Dev frame (Mac)", "dev", 1280, 800), log);
        wifi.onChange = new Runnable() { public void run() { frame.provisioning.onConnectivityChanged(); } };

        Slideshow slideshow = new Slideshow(frame.photos, frame.config.settings(), new Slideshow.Renderer() {
            public void show(PhotoStore.Photo p, File f, String fit) { log.info("screen: photo " + p.id + " (" + fit + ")"); }
            public void showEmpty() { log.info("screen: no photos yet"); }
            public void setScreenOn(boolean on) { log.info("screen: " + (on ? "on" : "off")); }
        }, Slideshow.systemClock());
        frame.photos.addListener(slideshow);
        frame.addSettingsListener(slideshow);
        frame.setDisplay(slideshow);
        frame.provisioning.addListener(new Provisioning.Listener() {
            public void onProvisioningChanged(Provisioning p) {
                log.info("mode: " + p.mode() + (p.lastError() != null ? " (" + p.lastError() + ")" : ""));
                if (p.mode() == Provisioning.Mode.SETUP) {
                    log.info("setup hotspot " + frame.config.hotspotSsid() + ", code " + frame.config.code());
                }
            }
        });

        frame.start(port);
        slideshow.start();
        log.info("id " + frame.config.id() + ", pairing code " + frame.config.code() + ", data in " + data.getAbsolutePath());

        if (!a.contains("--no-bonjour")) {
            final Process dnssd = new ProcessBuilder("dns-sd", "-R", frame.config.settings().name + " (dev)",
                    Frame.SERVICE_TYPE, "local", String.valueOf(frame.port()), "id=" + frame.config.id())
                    .redirectErrorStream(true).redirectOutput(ProcessBuilder.Redirect.DISCARD).start();
            Runtime.getRuntime().addShutdownHook(new Thread() { public void run() { dnssd.destroy(); } });
            log.info("advertising " + Frame.SERVICE_TYPE + " on port " + frame.port());
        }
        Thread.currentThread().join();
    }

    private static String arg(List<String> a, String name, String def) {
        int i = a.indexOf(name);
        return i >= 0 && i + 1 < a.size() ? a.get(i + 1) : def;
    }

    static final class FakeWifi implements Provisioning.WifiController {
        private String ssid;
        private boolean saved;
        private final HttpServer.Log log;
        Runnable onChange;

        FakeWifi(boolean online, HttpServer.Log log) {
            this.log = log;
            if (online) { ssid = "Home"; saved = true; }
        }

        public synchronized String connectedSsid() { return ssid; }
        public synchronized boolean hasSavedNetwork() { return saved; }
        public List<Provisioning.Network> lastScan() {
            return Arrays.asList(new Provisioning.Network("Home", 4, true), new Provisioning.Network("Home-IoT", 3, true),
                    new Provisioning.Network("Neighbor", 1, true), new Provisioning.Network("fail", 2, true));
        }
        public void scan() {}
        public void startHotspot(String s, String pass) { log.info("(fake) hotspot " + s + " up"); }
        public void stopHotspot() { log.info("(fake) hotspot down"); }
        public void connect(final String s, String password, final Provisioning.ConnectCallback cb) {
            new Thread() {
                public void run() {
                    try { Thread.sleep(2000); } catch (InterruptedException ignored) {}
                    if ("fail".equals(s)) { cb.onResult(false, "Wrong password for " + s); return; }
                    synchronized (FakeWifi.this) { ssid = s; saved = true; }
                    cb.onResult(true, null);
                    if (onChange != null) onChange.run();
                }
            }.start();
        }
    }

    static final class AwtInspector implements PhotoStore.ImageInspector {
        public int[] size(File jpeg) throws IOException {
            BufferedImage img = ImageIO.read(jpeg);
            if (img == null) throw new IOException("Not an image");
            return new int[] {img.getWidth(), img.getHeight()};
        }

        public void writeThumbnail(File jpeg, File out, int maxEdge) throws IOException {
            BufferedImage img = ImageIO.read(jpeg);
            if (img == null) throw new IOException("Not an image");
            double scale = Math.min(1.0, (double) maxEdge / Math.max(img.getWidth(), img.getHeight()));
            int w = Math.max(1, (int) Math.round(img.getWidth() * scale));
            int h = Math.max(1, (int) Math.round(img.getHeight() * scale));
            BufferedImage t = new BufferedImage(w, h, BufferedImage.TYPE_INT_RGB);
            Graphics2D g = t.createGraphics();
            g.setRenderingHint(RenderingHints.KEY_INTERPOLATION, RenderingHints.VALUE_INTERPOLATION_BILINEAR);
            g.drawImage(img, 0, 0, w, h, null);
            g.dispose();
            out.getParentFile().mkdirs();
            if (!ImageIO.write(t, "jpg", out)) throw new IOException("No JPEG writer");
        }
    }
}
