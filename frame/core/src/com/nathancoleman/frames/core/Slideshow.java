package com.nathancoleman.frames.core;

import java.util.ArrayList;
import java.util.Calendar;
import java.util.Collections;
import java.util.List;
import java.util.Random;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.TimeUnit;

/**
 * Which photo is on screen and when to change it: order, shuffle, the interval, manual
 * next/previous from the phone and the nightly sleep window. The platform only draws.
 */
public final class Slideshow implements Frame.Display, PhotoStore.Listener, Frame.SettingsListener {

    public interface Renderer {
        /** Draw this photo; called on a background thread, so post to the UI thread. */
        void show(PhotoStore.Photo photo, java.io.File file, String fit);

        /** No photos yet: show the "add photos from the app" screen. */
        void showEmpty();

        void setScreenOn(boolean on);
    }

    public interface Clock {
        /** Minutes since local midnight. */
        int minuteOfDay();
    }

    private final PhotoStore store;
    private final Renderer renderer;
    private final Clock clock;
    private final ScheduledExecutorService timer = Executors.newSingleThreadScheduledExecutor();
    private final Random random = new Random();
    private FrameConfig.Settings settings;
    private List<String> order = new ArrayList<>();
    private int index = -1;
    private boolean awake = true;
    /** Set by sleep/wake from the phone; cleared at the next scheduled boundary. */
    private Boolean manualAwake;
    private boolean lastScheduledSleep;
    private ScheduledFuture<?> advance;

    public Slideshow(PhotoStore store, FrameConfig.Settings settings, Renderer renderer, Clock clock) {
        this.store = store;
        this.settings = settings;
        this.renderer = renderer;
        this.clock = clock;
    }

    public static Clock systemClock() {
        return new Clock() {
            public int minuteOfDay() {
                Calendar c = Calendar.getInstance();
                return c.get(Calendar.HOUR_OF_DAY) * 60 + c.get(Calendar.MINUTE);
            }
        };
    }

    public synchronized void start() {
        rebuildOrder(null);
        lastScheduledSleep = inSleepWindow();
        render();
        reschedule();
        // Check the sleep window every minute.
        timer.scheduleAtFixedRate(new Runnable() {
            public void run() {
                checkSleep();
            }
        }, 60, 60, TimeUnit.SECONDS);
        checkSleep();
    }

    public void stop() {
        timer.shutdownNow();
    }

    /** Draws the current state again, e.g. when the screen's activity comes back. */
    public synchronized void redraw() {
        render();
        renderer.setScreenOn(awake);
    }

    @Override
    public void onPhotosChanged() {
        synchronized (this) {
            String current = currentPhotoId();
            int oldIndex = index;
            rebuildOrder(current);
            // The photo on screen was deleted: stay at the same position instead of jumping to the start.
            if (current != null && !order.contains(current) && !order.isEmpty()) {
                index = Math.max(0, Math.min(oldIndex, order.size() - 1));
            }
            String now = currentPhotoId();
            if (now == null || !now.equals(current)) render();
            if (current == null) reschedule();
        }
    }

    @Override
    public synchronized void onSettingsChanged(FrameConfig.Settings s) {
        boolean reorder = s.shuffle != settings.shuffle;
        settings = s;
        if (reorder) rebuildOrder(currentPhotoId());
        render();
        reschedule();
        checkSleep();
    }

    @Override
    public synchronized void command(String action, String photoId) throws HttpServer.HttpError {
        if ("next".equals(action)) {
            step(1);
        } else if ("previous".equals(action)) {
            step(-1);
        } else if ("show".equals(action)) {
            int i = order.indexOf(photoId);
            if (i < 0) throw new HttpServer.HttpError(404, "No such photo");
            index = i;
            render();
            reschedule();
        } else if ("sleep".equals(action)) {
            manualAwake = false;
            setAwake(false);
        } else if ("wake".equals(action)) {
            manualAwake = true;
            setAwake(true);
        } else {
            throw new HttpServer.HttpError(400, "action must be next, previous, show, sleep or wake");
        }
        if (("next".equals(action) || "previous".equals(action) || "show".equals(action)) && !awake) {
            manualAwake = true;
            setAwake(true);
        }
    }

    @Override
    public synchronized String currentPhotoId() {
        return index >= 0 && index < order.size() ? order.get(index) : null;
    }

    @Override
    public synchronized boolean isAwake() {
        return awake;
    }

    private void step(int delta) {
        if (order.isEmpty()) return;
        index = ((index + delta) % order.size() + order.size()) % order.size();
        if (delta > 0 && index == 0 && settings.shuffle && order.size() > 2) {
            String last = order.get(order.size() - 1);
            Collections.shuffle(order, random);
            // Don't show the same photo twice in a row across a reshuffle.
            if (order.get(0).equals(last)) Collections.swap(order, 0, order.size() - 1);
        }
        render();
        reschedule();
    }

    private void rebuildOrder(String keep) {
        List<String> ids = new ArrayList<>();
        for (PhotoStore.Photo p : store.list()) ids.add(p.id);
        if (settings.shuffle) Collections.shuffle(ids, random);
        order = ids;
        index = keep == null ? (ids.isEmpty() ? -1 : 0) : ids.indexOf(keep);
        if (index < 0 && !ids.isEmpty()) index = 0;
    }

    private void render() {
        String id = currentPhotoId();
        PhotoStore.Photo p = id == null ? null : store.get(id);
        if (p == null) {
            renderer.showEmpty();
        } else {
            renderer.show(p, store.file(id), settings.fit);
        }
    }

    private void reschedule() {
        if (advance != null) advance.cancel(false);
        advance = timer.scheduleAtFixedRate(new Runnable() {
            public void run() {
                synchronized (Slideshow.this) {
                    if (awake && order.size() > 1) step(1);
                }
            }
        }, settings.intervalSeconds, settings.intervalSeconds, TimeUnit.SECONDS);
    }

    synchronized void checkSleep() {
        boolean sleepNow = inSleepWindow();
        if (sleepNow != lastScheduledSleep) {
            lastScheduledSleep = sleepNow;
            manualAwake = null; // a schedule boundary overrides a manual sleep/wake
        }
        boolean want = manualAwake != null ? manualAwake : !sleepNow;
        if (want != awake) setAwake(want);
    }

    boolean inSleepWindow() {
        if (settings.sleepStart == null || settings.sleepEnd == null) return false;
        int start = minutes(settings.sleepStart);
        int end = minutes(settings.sleepEnd);
        int now = clock.minuteOfDay();
        if (start == end) return false;
        return start < end ? now >= start && now < end : now >= start || now < end;
    }

    private static int minutes(String hhmm) {
        return Integer.parseInt(hhmm.substring(0, 2)) * 60 + Integer.parseInt(hhmm.substring(3, 5));
    }

    private void setAwake(boolean on) {
        awake = on;
        renderer.setScreenOn(on);
    }
}
