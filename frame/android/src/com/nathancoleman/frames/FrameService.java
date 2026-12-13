package com.nathancoleman.frames;

import android.app.Notification;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.net.nsd.NsdManager;
import android.net.nsd.NsdServiceInfo;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.IBinder;
import android.util.DisplayMetrics;
import android.util.Log;
import android.view.WindowManager;

import com.nathancoleman.frames.core.Frame;
import com.nathancoleman.frames.core.FrameConfig;
import com.nathancoleman.frames.core.HttpServer;
import com.nathancoleman.frames.core.Provisioning;
import com.nathancoleman.frames.core.Slideshow;

import java.io.File;

/**
 * Owns the frame for the life of the process: the HTTP API, Wi-Fi setup, the slideshow and the
 * Bonjour advertisement. Runs in the foreground so Android doesn't kill it. MainActivity only draws.
 */
public final class FrameService extends Service {
    private static final String TAG = "Frames";
    private static volatile FrameService instance;

    Frame frame;
    Slideshow slideshow;
    private final DelegatingRenderer renderer = new DelegatingRenderer();
    private Handler handler;
    private NsdManager nsd;
    private NsdManager.RegistrationListener registration;
    private WifiManager.MulticastLock multicastLock;

    static FrameService get() {
        return instance;
    }

    @Override
    public void onCreate() {
        super.onCreate();
        instance = this;
        HandlerThread t = new HandlerThread("frame-wifi");
        t.start();
        handler = new Handler(t.getLooper());
        HttpServer.Log log = new HttpServer.Log() {
            public void info(String m) { Log.i(TAG, m); }
            public void error(String m, Throwable e) { Log.e(TAG, m, e); }
        };
        try {
            DisplayMetrics dm = new DisplayMetrics();
            ((WindowManager) getSystemService(Context.WINDOW_SERVICE)).getDefaultDisplay().getRealMetrics(dm);
            final Frame[] ref = new Frame[1];
            AndroidWifi wifi = new AndroidWifi(this, handler, new Runnable() {
                public void run() {
                    if (ref[0] != null) ref[0].provisioning.onConnectivityChanged();
                }
            });
            frame = new Frame(new File(getFilesDir(), "frame"), wifi, new AndroidInspector(),
                    new Frame.Info(Build.MANUFACTURER + " " + Build.MODEL, BuildInfo.VERSION,
                            Math.max(dm.widthPixels, dm.heightPixels), Math.min(dm.widthPixels, dm.heightPixels)), log);
            ref[0] = frame;
            slideshow = new Slideshow(frame.photos, frame.config.settings(), renderer, Slideshow.systemClock());
            frame.photos.addListener(slideshow);
            frame.addSettingsListener(slideshow);
            frame.addSettingsListener(new Frame.SettingsListener() {
                public void onSettingsChanged(FrameConfig.Settings s) { advertise(); }
            });
            frame.setDisplay(slideshow);
            frame.provisioning.addListener(new Provisioning.Listener() {
                public void onProvisioningChanged(Provisioning p) {
                    advertise();
                    renderer.onProvisioningChanged();
                }
            });
            frame.photos.repairThumbnails();
            frame.start(Frame.DEFAULT_PORT);
            slideshow.start();
        } catch (Exception e) {
            Log.e(TAG, "frame failed to start", e);
        }
        startForeground(1, new Notification.Builder(this)
                .setContentTitle("Frames")
                .setContentText("Showing photos")
                .setSmallIcon(android.R.drawable.ic_menu_gallery)
                .build());
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        return START_STICKY;
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    void attach(Slideshow.Renderer r, Runnable onProvisioningChanged) {
        renderer.target = r;
        renderer.provisioningCallback = onProvisioningChanged;
        if (slideshow != null) slideshow.redraw();
    }

    void detach(Slideshow.Renderer r) {
        if (renderer.target == r) {
            renderer.target = null;
            renderer.provisioningCallback = null;
        }
    }

    /** (Re)registers _frame._tcp with the frame's name and id, once it's on a network. */
    private synchronized void advertise() {
        if (frame == null) return;
        if (nsd == null) nsd = (NsdManager) getSystemService(Context.NSD_SERVICE);
        if (registration != null) {
            try {
                nsd.unregisterService(registration);
            } catch (IllegalArgumentException ignored) {
            }
            registration = null;
        }
        if (frame.provisioning.mode() != Provisioning.Mode.ONLINE) return;
        if (multicastLock == null) {
            multicastLock = ((WifiManager) getApplicationContext().getSystemService(Context.WIFI_SERVICE)).createMulticastLock("frames-mdns");
            multicastLock.setReferenceCounted(false);
        }
        multicastLock.acquire();
        NsdServiceInfo info = new NsdServiceInfo();
        info.setServiceName(frame.config.settings().name);
        info.setServiceType(Frame.SERVICE_TYPE);
        info.setPort(frame.port());
        info.setAttribute("id", frame.config.id());
        registration = new NsdManager.RegistrationListener() {
            public void onServiceRegistered(NsdServiceInfo s) { Log.i(TAG, "advertising as " + s.getServiceName()); }
            public void onRegistrationFailed(NsdServiceInfo s, int code) { Log.w(TAG, "NSD registration failed " + code); }
            public void onServiceUnregistered(NsdServiceInfo s) {}
            public void onUnregistrationFailed(NsdServiceInfo s, int code) {}
        };
        nsd.registerService(info, NsdManager.PROTOCOL_DNS_SD, registration);
    }

    /** Lets the slideshow keep running while the activity is gone or recreated. */
    private static final class DelegatingRenderer implements Slideshow.Renderer {
        volatile Slideshow.Renderer target;
        volatile Runnable provisioningCallback;

        public void show(com.nathancoleman.frames.core.PhotoStore.Photo p, File f, String fit) {
            Slideshow.Renderer t = target;
            if (t != null) t.show(p, f, fit);
        }

        public void showEmpty() {
            Slideshow.Renderer t = target;
            if (t != null) t.showEmpty();
        }

        public void setScreenOn(boolean on) {
            Slideshow.Renderer t = target;
            if (t != null) t.setScreenOn(on);
        }

        void onProvisioningChanged() {
            Runnable r = provisioningCallback;
            if (r != null) r.run();
        }
    }
}
