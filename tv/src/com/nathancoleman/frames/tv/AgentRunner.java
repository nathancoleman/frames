package com.nathancoleman.frames.tv;

import android.content.Context;
import android.content.SharedPreferences;
import android.graphics.Point;
import android.hardware.display.DisplayManager;
import android.os.Build;
import android.util.Log;
import android.view.Display;

import java.io.BufferedReader;
import java.io.File;
import java.io.FileInputStream;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.TimeZone;

/**
 * Runs the Go frame agent (libframeagent.so, exec'd from nativeLibraryDir) and restarts it with
 * backoff when it exits. One per app process. MainActivity starts it whenever it comes to the
 * foreground, so the frame works even if the system blocks AgentService; the service only keeps
 * it going while the app is in the background.
 */
final class AgentRunner {
    static final String TAG = "FramesAgent";
    static final String DEFAULT_SERVER = "https://frames.nathancoleman.dev";
    static final String PREVIEW = "127.0.0.1:8098";
    private static final String PREFS = "frames";
    private static final String KEY_SERVER = "server";

    private static AgentRunner instance;

    static synchronized AgentRunner get(Context c) {
        if (instance == null) instance = new AgentRunner(c.getApplicationContext());
        return instance;
    }

    private final Context ctx;
    final int width, height;
    private Thread supervisor;
    private Process process;
    private boolean restartNow;

    private AgentRunner(Context ctx) {
        this.ctx = ctx;
        Point p = new Point();
        DisplayManager dm = (DisplayManager) ctx.getSystemService(Context.DISPLAY_SERVICE);
        dm.getDisplay(Display.DEFAULT_DISPLAY).getRealSize(p);
        int w = Math.max(p.x, p.y), h = Math.min(p.x, p.y);
        // The server renders photos up to 2048 px a side; a 4K UI gets 1080p, which the
        // WebView scales up.
        while (w > 2048 || h > 2048) {
            w /= 2;
            h /= 2;
        }
        width = w;
        height = h;
    }

    static String server(Context c) {
        return c.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getString(KEY_SERVER, DEFAULT_SERVER);
    }

    /** Saves a new server; returns true if it changed. */
    static boolean setServer(Context c, String server) {
        SharedPreferences sp = c.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        if (server.equals(sp.getString(KEY_SERVER, DEFAULT_SERVER))) return false;
        sp.edit().putString(KEY_SERVER, server).commit();
        return true;
    }

    synchronized void ensureRunning() {
        if (supervisor != null && supervisor.isAlive()) return;
        supervisor = new Thread(this::supervise, "frame-agent-supervisor");
        supervisor.setDaemon(true);
        supervisor.start();
    }

    /** Stops the agent; the supervisor starts it again at once (with the current server). */
    synchronized void restart() {
        if (process != null) {
            restartNow = true;
            process.destroy();
        }
        ensureRunning();
    }

    private void supervise() {
        long backoff = 1000;
        while (true) {
            killStale();
            List<String> cmd = command();
            Log.i(TAG, "starting: " + cmd);
            long started = System.currentTimeMillis();
            Process p;
            try {
                p = new ProcessBuilder(cmd).redirectErrorStream(true).start();
            } catch (Exception e) {
                Log.e(TAG, "exec failed", e);
                p = null;
            }
            if (p != null) {
                synchronized (this) { process = p; }
                try (BufferedReader r = new BufferedReader(new InputStreamReader(p.getInputStream(), StandardCharsets.UTF_8))) {
                    String line;
                    while ((line = r.readLine()) != null) Log.i(TAG, line);
                } catch (Exception e) {
                    Log.w(TAG, "reading output", e);
                }
                int code = -1;
                try { code = p.waitFor(); } catch (InterruptedException ignored) { }
                Log.w(TAG, "agent exited with " + code);
                synchronized (this) { process = null; }
            }
            boolean now;
            synchronized (this) { now = restartNow; restartNow = false; }
            if (now) { backoff = 1000; continue; }
            if (System.currentTimeMillis() - started > 60_000) backoff = 1000;
            Log.i(TAG, "restarting in " + backoff + " ms");
            try { Thread.sleep(backoff); } catch (InterruptedException ignored) { }
            backoff = Math.min(backoff * 2, 60_000);
        }
    }

    private List<String> command() {
        File data = new File(ctx.getFilesDir(), "agent");
        data.mkdirs();
        List<String> c = new ArrayList<>();
        c.add(ctx.getApplicationInfo().nativeLibraryDir + "/libframeagent.so");
        c.add("--tv");
        c.add("--data"); c.add(data.getAbsolutePath());
        c.add("--dev-size"); c.add(width + "x" + height);
        c.add("--preview-addr"); c.add(PREVIEW);
        c.add("--server"); c.add(server(ctx));
        c.add("--model"); c.add("Android TV (" + Build.MANUFACTURER + " " + Build.MODEL + ")");
        c.add("--tz"); c.add(TimeZone.getDefault().getID());
        return c;
    }

    /** Kills an agent left over from an earlier app process (it would hold the preview port). */
    private void killStale() {
        File pidFile = new File(new File(ctx.getFilesDir(), "agent"), "agent.pid");
        try {
            String s = read(pidFile).trim();
            if (s.isEmpty()) return;
            int pid = Integer.parseInt(s);
            String cmdline = read(new File("/proc/" + pid + "/cmdline"));
            if (cmdline.contains("libframeagent")) {
                Log.w(TAG, "stopping leftover agent " + pid);
                android.os.Process.killProcess(pid);
                Thread.sleep(300);
            }
        } catch (Exception ignored) {
        }
    }

    private static String read(File f) throws Exception {
        try (FileInputStream in = new FileInputStream(f)) {
            byte[] b = new byte[4096];
            int n = in.read(b);
            return n > 0 ? new String(b, 0, n, StandardCharsets.UTF_8) : "";
        }
    }
}
