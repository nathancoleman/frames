package com.nathancoleman.frames.tv;

import android.app.Activity;
import android.content.Intent;
import android.graphics.Color;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;
import android.view.Gravity;
import android.view.KeyEvent;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.view.WindowManager;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;
import android.widget.TextView;

import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * Full-screen kiosk: a WebView on the agent's /kiosk page. Remote left/right/centre become
 * presses on the agent's preview /touch endpoint, so they go through the frame's own touch zones.
 */
public class MainActivity extends Activity {
    private static final String TAG = AgentRunner.TAG;
    private static final String BASE = "http://" + AgentRunner.PREVIEW;

    private final Handler main = new Handler(Looper.getMainLooper());
    private final ExecutorService net = Executors.newSingleThreadExecutor();
    private WebView web;
    private TextView starting;
    private boolean started, waiting;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(Color.BLACK);
        web = new WebView(this);
        web.setBackgroundColor(Color.BLACK);
        web.getSettings().setJavaScriptEnabled(true);
        web.setFocusable(false);
        web.setFocusableInTouchMode(false);
        web.setVerticalScrollBarEnabled(false);
        web.setHorizontalScrollBarEnabled(false);
        web.setVisibility(View.INVISIBLE);
        web.setWebViewClient(new WebViewClient() {
            @Override
            public void onReceivedError(WebView v, WebResourceRequest req, WebResourceError err) {
                if (req.isForMainFrame()) {
                    Log.w(TAG, "kiosk page: " + err.getDescription());
                    showStarting();
                }
            }

            @Override
            public void onPageFinished(WebView v, String url) {
                if (url.startsWith(BASE)) {
                    web.setVisibility(View.VISIBLE);
                    starting.setVisibility(View.GONE);
                }
            }
        });
        root.addView(web, new FrameLayout.LayoutParams(-1, -1));
        starting = new TextView(this);
        starting.setText("Starting…");
        starting.setTextColor(0xffc9ccd2);
        starting.setTextSize(28);
        starting.setGravity(Gravity.CENTER);
        root.addView(starting, new FrameLayout.LayoutParams(-1, -1));
        setContentView(root);
        handleIntent(getIntent());
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        handleIntent(intent);
    }

    /** --es server URL saves the server and restarts the agent with it. */
    private void handleIntent(Intent intent) {
        String server = intent == null ? null : intent.getStringExtra("server");
        if (server == null || server.trim().isEmpty()) return;
        if (AgentRunner.setServer(this, server.trim())) {
            Log.i(TAG, "server is now " + server.trim());
            AgentRunner.get(this).restart();
            showStarting();
        }
    }

    @Override
    protected void onStart() {
        super.onStart();
        // The agent's life follows this activity while it is in front; the service keeps it
        // going in the background if the system lets it.
        AgentRunner.get(this).ensureRunning();
        try {
            startForegroundService(new Intent(this, AgentService.class));
        } catch (Exception e) {
            Log.w(TAG, "couldn't start the service; the agent runs while the app is open", e);
        }
        if (!started) showStarting();
    }

    @Override
    protected void onResume() {
        super.onResume();
        immersive();
    }

    @Override
    public void onWindowFocusChanged(boolean hasFocus) {
        super.onWindowFocusChanged(hasFocus);
        if (hasFocus) immersive();
    }

    private void immersive() {
        if (Build.VERSION.SDK_INT >= 30) {
            WindowInsetsController c = getWindow().getInsetsController();
            if (c != null) {
                c.hide(WindowInsets.Type.systemBars());
                c.setSystemBarsBehavior(WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE);
            }
        } else {
            getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY
                    | View.SYSTEM_UI_FLAG_FULLSCREEN | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION
                    | View.SYSTEM_UI_FLAG_LAYOUT_STABLE | View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN
                    | View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION);
        }
    }

    /** Shows "Starting…" and loads the kiosk once the preview server answers. */
    private void showStarting() {
        started = false;
        starting.setVisibility(View.VISIBLE);
        web.setVisibility(View.INVISIBLE);
        if (waiting) return;
        waiting = true;
        net.execute(() -> {
            while (!isDestroyed()) {
                try {
                    HttpURLConnection c = (HttpURLConnection) new URL(BASE + "/kiosk").openConnection();
                    c.setConnectTimeout(1000);
                    c.setReadTimeout(2000);
                    int code = c.getResponseCode();
                    c.disconnect();
                    if (code == 200) break;
                } catch (Exception ignored) {
                }
                try { Thread.sleep(500); } catch (InterruptedException e) { return; }
            }
            main.post(() -> {
                waiting = false;
                started = true;
                web.loadUrl(BASE + "/kiosk");
            });
        });
    }

    @Override
    public boolean dispatchKeyEvent(KeyEvent e) {
        float zone;
        switch (e.getKeyCode()) {
            case KeyEvent.KEYCODE_DPAD_LEFT: zone = 1f / 6; break;
            case KeyEvent.KEYCODE_DPAD_RIGHT: zone = 5f / 6; break;
            case KeyEvent.KEYCODE_DPAD_CENTER:
            case KeyEvent.KEYCODE_ENTER:
            case KeyEvent.KEYCODE_NUMPAD_ENTER: zone = 0.5f; break;
            default: return super.dispatchKeyEvent(e);
        }
        if (e.getAction() == KeyEvent.ACTION_DOWN && e.getRepeatCount() == 0) {
            AgentRunner r = AgentRunner.get(this);
            final int x = Math.round(r.width * zone), y = r.height / 2;
            net.execute(() -> { post(x, y, true); post(x, y, false); });
        }
        return true;
    }

    /** One press or release on the preview's /touch: {"x","y","down"} in display pixels. */
    private static void post(int x, int y, boolean down) {
        try {
            HttpURLConnection c = (HttpURLConnection) new URL(BASE + "/touch").openConnection();
            c.setConnectTimeout(1000);
            c.setReadTimeout(2000);
            c.setRequestMethod("POST");
            c.setDoOutput(true);
            c.setRequestProperty("Content-Type", "application/json");
            byte[] body = ("{\"x\":" + x + ",\"y\":" + y + ",\"down\":" + down + "}").getBytes(StandardCharsets.UTF_8);
            try (OutputStream o = c.getOutputStream()) { o.write(body); }
            c.getResponseCode();
            c.disconnect();
        } catch (Exception ex) {
            Log.w(TAG, "touch: " + ex);
        }
    }

    @Override
    protected void onDestroy() {
        net.shutdownNow();
        web.destroy();
        super.onDestroy();
    }
}
