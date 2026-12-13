package com.nathancoleman.frames;

import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.graphics.Bitmap;
import android.graphics.Color;
import android.graphics.Typeface;
import android.net.wifi.WifiManager;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.provider.Settings;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowManager;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;

import com.nathancoleman.frames.core.Frame;
import com.nathancoleman.frames.core.HttpServer;
import com.nathancoleman.frames.core.PhotoStore;
import com.nathancoleman.frames.core.Provisioning;
import com.nathancoleman.frames.core.Slideshow;

import java.io.File;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * The screen. Draws what FrameService's slideshow says, cross-fading between photos, and the
 * setup, empty and menu panels. Tap the left or right third for previous/next; hold anywhere
 * for 2 s for the menu, which always has a way into Android Settings.
 */
public final class MainActivity extends Activity implements Slideshow.Renderer {
    private static final long FADE_MS = 900;
    private static final long HOLD_MS = 2000;

    private final Handler ui = new Handler(Looper.getMainLooper());
    private final ExecutorService decoder = Executors.newSingleThreadExecutor();
    private ImageView background;
    private ImageView[] photoViews;
    private int front;
    private View sleepCover;
    private LinearLayout panel;
    private boolean menuOpen;
    private boolean empty;
    private int screenW, screenH;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        startService(new Intent(this, FrameService.class));

        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(Color.BLACK);
        background = image(ImageView.ScaleType.CENTER_CROP);
        background.setAlpha(0.45f);
        root.addView(background, match());
        photoViews = new ImageView[] {image(ImageView.ScaleType.CENTER_CROP), image(ImageView.ScaleType.CENTER_CROP)};
        for (ImageView v : photoViews) {
            v.setAlpha(0f);
            root.addView(v, match());
        }
        panel = new LinearLayout(this);
        panel.setOrientation(LinearLayout.VERTICAL);
        panel.setGravity(Gravity.CENTER);
        panel.setPadding(48, 48, 48, 48);
        panel.setBackgroundColor(0xE6000000);
        panel.setVisibility(View.GONE);
        root.addView(panel, match());
        sleepCover = new View(this);
        sleepCover.setBackgroundColor(Color.BLACK);
        sleepCover.setVisibility(View.GONE);
        root.addView(sleepCover, match());
        root.setOnTouchListener(new TouchHandler());
        setContentView(root);
    }

    @Override
    protected void onResume() {
        super.onResume();
        hideSystemUi();
        screenW = getResources().getDisplayMetrics().widthPixels;
        screenH = getResources().getDisplayMetrics().heightPixels;
        attachWhenReady(0);
    }

    /** The service may still be starting; retry briefly. */
    private void attachWhenReady(final int tries) {
        FrameService s = FrameService.get();
        if (s != null && s.frame != null) {
            s.attach(this, new Runnable() {
                public void run() {
                    ui.post(new Runnable() { public void run() { updatePanel(); } });
                }
            });
            updatePanel();
        } else if (tries < 50) {
            ui.postDelayed(new Runnable() { public void run() { attachWhenReady(tries + 1); } }, 200);
        }
    }

    @Override
    protected void onPause() {
        FrameService s = FrameService.get();
        if (s != null) s.detach(this);
        super.onPause();
    }

    @Override
    public void onWindowFocusChanged(boolean hasFocus) {
        super.onWindowFocusChanged(hasFocus);
        if (hasFocus) hideSystemUi();
    }

    @Override
    public void onBackPressed() {
        if (menuOpen) {
            menuOpen = false;
            updatePanel();
        }
        // Otherwise ignore: this is the home screen.
    }

    private void hideSystemUi() {
        getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY
                | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION | View.SYSTEM_UI_FLAG_FULLSCREEN
                | View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION | View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN
                | View.SYSTEM_UI_FLAG_LAYOUT_STABLE);
    }

    // ---- Slideshow.Renderer (called off the UI thread) ----

    @Override
    public void show(PhotoStore.Photo photo, final File file, final String fit) {
        decoder.execute(new Runnable() {
            public void run() {
                final Bitmap b = AndroidInspector.decode(file, Math.max(1, screenW), Math.max(1, screenH));
                final Bitmap bg = "fit".equals(fit) ? AndroidInspector.decode(file, 24, 24) : null;
                ui.post(new Runnable() {
                    public void run() {
                        empty = false;
                        crossfade(b, bg, fit);
                        updatePanel();
                    }
                });
            }
        });
    }

    @Override
    public void showEmpty() {
        ui.post(new Runnable() {
            public void run() {
                empty = true;
                for (ImageView v : photoViews) {
                    v.setImageDrawable(null);
                    v.setAlpha(0f);
                }
                background.setImageDrawable(null);
                updatePanel();
            }
        });
    }

    @Override
    public void setScreenOn(final boolean on) {
        ui.post(new Runnable() {
            public void run() {
                sleepCover.setVisibility(on ? View.GONE : View.VISIBLE);
                // Android 6 apps can't switch the backlight off without root; dim it to the minimum.
                WindowManager.LayoutParams lp = getWindow().getAttributes();
                lp.screenBrightness = on ? WindowManager.LayoutParams.BRIGHTNESS_OVERRIDE_NONE : 0.01f;
                getWindow().setAttributes(lp);
            }
        });
    }

    private void crossfade(Bitmap b, Bitmap bg, String fit) {
        if (b == null) return;
        int next = 1 - front;
        final ImageView in = photoViews[next];
        final ImageView out = photoViews[front];
        in.setScaleType("fit".equals(fit) ? ImageView.ScaleType.FIT_CENTER : ImageView.ScaleType.CENTER_CROP);
        in.setImageBitmap(b);
        in.bringToFront();
        panel.bringToFront();
        sleepCover.bringToFront();
        in.setAlpha(0f);
        in.animate().alpha(1f).setDuration(FADE_MS).withEndAction(new Runnable() {
            public void run() {
                out.setImageDrawable(null);
                out.setAlpha(0f);
            }
        }).start();
        if (bg != null) {
            background.setImageBitmap(Bitmap.createScaledBitmap(bg, Math.max(1, bg.getWidth()), Math.max(1, bg.getHeight()), true));
            background.setVisibility(View.VISIBLE);
        } else {
            background.setVisibility(View.GONE);
        }
        front = next;
    }

    // ---- Panels ----

    private void updatePanel() {
        FrameService s = FrameService.get();
        if (s == null || s.frame == null) return;
        Frame f = s.frame;
        Provisioning.Mode mode = f.provisioning.mode();
        panel.removeAllViews();
        if (menuOpen) {
            buildMenu(f);
        } else if (mode == Provisioning.Mode.SETUP) {
            text("Set up this frame", 40, true);
            text("Open the Frames app on your iPhone and tap Add Frame.", 22, false);
            spacer();
            text("Code", 18, false);
            text(spaced(f.config.code()), 72, true);
            text("Hotspot " + f.config.hotspotSsid(), 20, false);
            String err = f.provisioning.lastError();
            if (err != null) {
                spacer();
                TextView e = text(err, 22, false);
                e.setTextColor(0xFFFF8A80);
            }
        } else if (mode == Provisioning.Mode.CONNECTING) {
            text("Joining Wi-Fi…", 40, true);
            text("This takes up to a minute.", 22, false);
        } else if (mode == Provisioning.Mode.STARTING) {
            text("Starting…", 32, true);
        } else if (empty) {
            text(f.config.settings().name, 40, true);
            text("Add photos from the Frames app on your iPhone.", 22, false);
            spacer();
            text("Pairing code " + spaced(f.config.code()), 20, false);
        }
        panel.setVisibility(panel.getChildCount() > 0 ? View.VISIBLE : View.GONE);
        panel.bringToFront();
        sleepCover.bringToFront();
    }

    private void buildMenu(final Frame f) {
        text(f.config.settings().name, 36, true);
        String ssid = f.provisioning.mode() == Provisioning.Mode.ONLINE ? wifiLine() : f.provisioning.mode().name().toLowerCase(Locale.US);
        text(ssid, 20, false);
        text("Pairing code " + spaced(f.config.code()), 20, false);
        text("Version " + BuildInfo.VERSION + " · " + f.photos.list().size() + " photos", 16, false);
        spacer();
        LinearLayout row = new LinearLayout(this);
        row.setGravity(Gravity.CENTER);
        row.addView(button("Close", new Runnable() {
            public void run() { menuOpen = false; updatePanel(); }
        }));
        row.addView(button("Wi-Fi setup", new Runnable() {
            public void run() {
                menuOpen = false;
                new Thread() { public void run() { f.provisioning.forceSetup(); } }.start();
            }
        }));
        row.addView(button("Android settings", new Runnable() {
            public void run() {
                menuOpen = false;
                updatePanel();
                startActivity(new Intent(Settings.ACTION_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
            }
        }));
        panel.addView(row);
    }

    private String wifiLine() {
        WifiManager wm = (WifiManager) getApplicationContext().getSystemService(Context.WIFI_SERVICE);
        int ip = wm.getConnectionInfo().getIpAddress();
        String ssid = wm.getConnectionInfo().getSSID();
        return String.format(Locale.US, "%s · %d.%d.%d.%d", ssid == null ? "" : ssid.replace("\"", ""),
                ip & 0xff, (ip >> 8) & 0xff, (ip >> 16) & 0xff, (ip >> 24) & 0xff);
    }

    private static String spaced(String code) {
        return code.length() == 8 ? code.substring(0, 4) + " " + code.substring(4) : code;
    }

    private TextView text(String s, int sp, boolean bold) {
        TextView t = new TextView(this);
        t.setText(s);
        t.setTextSize(sp);
        t.setTextColor(Color.WHITE);
        t.setGravity(Gravity.CENTER);
        if (bold) t.setTypeface(Typeface.DEFAULT_BOLD);
        t.setPadding(0, 6, 0, 6);
        panel.addView(t);
        return t;
    }

    private void spacer() {
        View v = new View(this);
        panel.addView(v, new LinearLayout.LayoutParams(1, 32));
    }

    private Button button(String label, final Runnable action) {
        Button b = new Button(this);
        b.setText(label);
        b.setTextSize(20);
        b.setOnClickListener(new View.OnClickListener() {
            public void onClick(View v) { action.run(); }
        });
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        lp.setMargins(16, 0, 16, 0);
        b.setLayoutParams(lp);
        return b;
    }

    private ImageView image(ImageView.ScaleType type) {
        ImageView v = new ImageView(this);
        v.setScaleType(type);
        return v;
    }

    private static FrameLayout.LayoutParams match() {
        return new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT);
    }

    /** Tap left/right third: previous/next. Tap while asleep: wake. Hold 2 s: menu. */
    private final class TouchHandler implements View.OnTouchListener {
        private float downX, downY;
        private boolean held;
        private final Runnable hold = new Runnable() {
            public void run() {
                held = true;
                menuOpen = true;
                updatePanel();
            }
        };

        @Override
        public boolean onTouch(View v, MotionEvent e) {
            switch (e.getActionMasked()) {
                case MotionEvent.ACTION_DOWN:
                    downX = e.getX();
                    downY = e.getY();
                    held = false;
                    ui.postDelayed(hold, HOLD_MS);
                    return true;
                case MotionEvent.ACTION_MOVE:
                    if (Math.abs(e.getX() - downX) > 40 || Math.abs(e.getY() - downY) > 40) ui.removeCallbacks(hold);
                    return true;
                case MotionEvent.ACTION_UP:
                    ui.removeCallbacks(hold);
                    if (!held && !menuOpen) tap(e.getX(), v.getWidth());
                    return true;
                case MotionEvent.ACTION_CANCEL:
                    ui.removeCallbacks(hold);
                    return true;
                default:
                    return false;
            }
        }

        private void tap(float x, int width) {
            FrameService s = FrameService.get();
            if (s == null || s.slideshow == null) return;
            final Slideshow show = s.slideshow;
            final String action = !show.isAwake() ? "wake" : x < width / 3f ? "previous" : x > width * 2 / 3f ? "next" : null;
            if (action == null) return;
            new Thread() {
                public void run() {
                    try {
                        show.command(action, null);
                    } catch (HttpServer.HttpError ignored) {
                    }
                }
            }.start();
        }
    }
}
