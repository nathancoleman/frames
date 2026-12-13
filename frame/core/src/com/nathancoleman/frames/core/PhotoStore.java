package com.nathancoleman.frames.core;

import java.io.File;
import java.io.IOException;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.regex.Pattern;

/**
 * Photos on disk: photos/&lt;id&gt;.jpg, thumbs/&lt;id&gt;.jpg and photos.json, which holds the
 * slideshow order. Image work (size, thumbnails) is platform code behind {@link ImageInspector}.
 */
public final class PhotoStore {
    public static final int THUMB_EDGE = 360;
    private static final Pattern ID = Pattern.compile("^[A-Za-z0-9-]{1,64}$");

    public interface ImageInspector {
        /** Returns {width, height} after EXIF rotation, or throws if the file is not a readable image. */
        int[] size(File jpeg) throws IOException;

        void writeThumbnail(File jpeg, File out, int maxEdge) throws IOException;
    }

    public interface Listener {
        void onPhotosChanged();
    }

    public static final class Photo {
        public final String id;
        public final int width;
        public final int height;
        public final long addedAt;
        public final long bytes;

        Photo(String id, int width, int height, long addedAt, long bytes) {
            this.id = id;
            this.width = width;
            this.height = height;
            this.addedAt = addedAt;
            this.bytes = bytes;
        }

        public Map<String, Object> toJson() {
            return Json.obj("id", id, "width", width, "height", height, "addedAt", addedAt, "bytes", bytes);
        }
    }

    private final File photosDir;
    private final File thumbsDir;
    private final File index;
    private final ImageInspector inspector;
    private final List<Photo> photos = new ArrayList<>();
    private final List<Listener> listeners = new CopyOnWriteArrayList<>();

    public PhotoStore(File root, ImageInspector inspector) throws IOException {
        this.photosDir = new File(root, "photos");
        this.thumbsDir = new File(root, "thumbs");
        this.index = new File(root, "photos.json");
        this.inspector = inspector;
        if (!photosDir.isDirectory() && !photosDir.mkdirs()) throw new IOException("Cannot create " + photosDir);
        if (!thumbsDir.isDirectory() && !thumbsDir.mkdirs()) throw new IOException("Cannot create " + thumbsDir);
        load();
    }

    public void addListener(Listener l) {
        listeners.add(l);
    }

    @SuppressWarnings("unchecked")
    private void load() throws IOException {
        Object raw = Files2.readJson(index);
        Set<String> seen = new HashSet<>();
        if (raw instanceof List) {
            for (Object o : (List<Object>) raw) {
                if (!(o instanceof Map)) continue;
                Map<String, Object> m = (Map<String, Object>) o;
                String id = Json.str(m, "id");
                if (id == null || !seen.add(id) || !file(id).isFile()) continue;
                photos.add(new Photo(id, num(m, "width"), num(m, "height"), num(m, "addedAt"), file(id).length()));
            }
        }
        // Recover photos that are on disk but missing from the index (e.g. a crash mid-upload).
        File[] files = photosDir.listFiles();
        boolean dirty = false;
        if (files != null) {
            for (File f : files) {
                String name = f.getName();
                if (!name.endsWith(".jpg")) continue;
                String id = name.substring(0, name.length() - 4);
                if (seen.contains(id) || !ID.matcher(id).matches()) continue;
                try {
                    int[] size = inspector.size(f);
                    photos.add(new Photo(id, size[0], size[1], f.lastModified(), f.length()));
                    seen.add(id);
                    dirty = true;
                } catch (IOException e) {
                    f.delete();
                }
            }
        }
        if (dirty) save();
    }

    private static int num(Map<String, Object> m, String k) {
        Long v = Json.num(m, k);
        return v == null ? 0 : v.intValue();
    }

    private void save() throws IOException {
        List<Object> out = new ArrayList<>();
        for (Photo p : photos) out.add(p.toJson());
        Files2.writeJson(index, out);
    }

    public synchronized List<Photo> list() {
        return Collections.unmodifiableList(new ArrayList<>(photos));
    }

    public synchronized Photo get(String id) {
        for (Photo p : photos) if (p.id.equals(id)) return p;
        return null;
    }

    public File file(String id) {
        return new File(photosDir, id + ".jpg");
    }

    public File thumb(String id) {
        return new File(thumbsDir, id + ".jpg");
    }

    public static boolean isValidId(String id) {
        return id != null && ID.matcher(id).matches();
    }

    /**
     * Adds a JPEG at the end of the slideshow. A client-chosen id makes retries safe: uploading
     * the same id twice returns the existing photo.
     */
    public Photo add(byte[] jpeg, String clientId) throws IOException, HttpServer.HttpError {
        if (jpeg.length < 4 || (jpeg[0] & 0xff) != 0xFF || (jpeg[1] & 0xff) != 0xD8) {
            throw new HttpServer.HttpError(415, "Upload a JPEG");
        }
        String id;
        if (clientId != null) {
            if (!isValidId(clientId)) throw new HttpServer.HttpError(400, "Photo id must be 1–64 letters, digits or dashes");
            Photo existing = get(clientId);
            if (existing != null) return existing;
            id = clientId;
        } else {
            id = Files2.randomHex(8);
        }
        File f = file(id);
        Files2.writeAtomic(f, jpeg);
        int[] size;
        try {
            size = inspector.size(f);
            inspector.writeThumbnail(f, thumb(id), THUMB_EDGE);
        } catch (IOException e) {
            f.delete();
            thumb(id).delete();
            throw new HttpServer.HttpError(415, "That JPEG could not be read");
        }
        Photo p = new Photo(id, size[0], size[1], System.currentTimeMillis(), jpeg.length);
        synchronized (this) {
            Photo existing = get(id);
            if (existing != null) return existing;
            photos.add(p);
            save();
        }
        notifyChanged();
        return p;
    }

    public boolean delete(String id) throws IOException {
        synchronized (this) {
            Photo p = get(id);
            if (p == null) return false;
            photos.remove(p);
            save();
        }
        file(id).delete();
        thumb(id).delete();
        notifyChanged();
        return true;
    }

    /** Applies a new order. Ids must be exactly the current photos, each once. */
    public void reorder(List<String> ids) throws IOException, HttpServer.HttpError {
        synchronized (this) {
            if (ids.size() != photos.size() || new HashSet<>(ids).size() != ids.size()) {
                throw new HttpServer.HttpError(409, "Order must list every photo exactly once");
            }
            List<Photo> next = new ArrayList<>();
            for (String id : ids) {
                Photo p = get(id);
                if (p == null) throw new HttpServer.HttpError(409, "Unknown photo " + id);
                next.add(p);
            }
            photos.clear();
            photos.addAll(next);
            save();
        }
        notifyChanged();
    }

    /** Rebuilds missing thumbnails (e.g. after copying photos in by hand). */
    public void repairThumbnails() {
        for (Photo p : list()) {
            File t = thumb(p.id);
            if (t.isFile()) continue;
            try {
                inspector.writeThumbnail(file(p.id), t, THUMB_EDGE);
            } catch (IOException ignored) {
            }
        }
    }

    private void notifyChanged() {
        for (Listener l : listeners) l.onPhotosChanged();
    }
}
