package com.nathancoleman.frames;

import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Matrix;
import android.media.ExifInterface;

import com.nathancoleman.frames.core.PhotoStore;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.IOException;

/** Image sizes and thumbnails with BitmapFactory, honouring EXIF rotation. */
final class AndroidInspector implements PhotoStore.ImageInspector {

    @Override
    public int[] size(File jpeg) throws IOException {
        BitmapFactory.Options o = new BitmapFactory.Options();
        o.inJustDecodeBounds = true;
        BitmapFactory.decodeFile(jpeg.getPath(), o);
        if (o.outWidth <= 0 || o.outHeight <= 0) throw new IOException("Not an image");
        int rot = rotation(jpeg);
        return rot == 90 || rot == 270 ? new int[] {o.outHeight, o.outWidth} : new int[] {o.outWidth, o.outHeight};
    }

    @Override
    public void writeThumbnail(File jpeg, File out, int maxEdge) throws IOException {
        Bitmap b = decode(jpeg, maxEdge, maxEdge);
        if (b == null) throw new IOException("Not an image");
        ByteArrayOutputStream buf = new ByteArrayOutputStream();
        b.compress(Bitmap.CompressFormat.JPEG, 80, buf);
        b.recycle();
        com.nathancoleman.frames.core.Files2.writeAtomic(out, buf.toByteArray());
    }

    /** Decodes no larger than needed for maxW x maxH, scaled and rotated upright. */
    static Bitmap decode(File jpeg, int maxW, int maxH) {
        BitmapFactory.Options o = new BitmapFactory.Options();
        o.inJustDecodeBounds = true;
        BitmapFactory.decodeFile(jpeg.getPath(), o);
        if (o.outWidth <= 0) return null;
        int rot = rotation(jpeg);
        int w = rot % 180 == 0 ? o.outWidth : o.outHeight;
        int h = rot % 180 == 0 ? o.outHeight : o.outWidth;
        int sample = 1;
        while (w / (sample * 2) >= maxW && h / (sample * 2) >= maxH) sample *= 2;
        o = new BitmapFactory.Options();
        o.inSampleSize = sample;
        o.inPreferredConfig = Bitmap.Config.ARGB_8888;
        Bitmap b = BitmapFactory.decodeFile(jpeg.getPath(), o);
        if (b == null) return null;
        float scale = Math.min(1f, Math.min((float) maxW / (rot % 180 == 0 ? b.getWidth() : b.getHeight()),
                (float) maxH / (rot % 180 == 0 ? b.getHeight() : b.getWidth())));
        if (rot == 0 && scale >= 0.999f) return b;
        Matrix m = new Matrix();
        m.postRotate(rot);
        m.postScale(scale, scale);
        Bitmap out = Bitmap.createBitmap(b, 0, 0, b.getWidth(), b.getHeight(), m, true);
        if (out != b) b.recycle();
        return out;
    }

    static int rotation(File jpeg) {
        try {
            int o = new ExifInterface(jpeg.getPath()).getAttributeInt(ExifInterface.TAG_ORIENTATION, ExifInterface.ORIENTATION_NORMAL);
            switch (o) {
                case ExifInterface.ORIENTATION_ROTATE_90: return 90;
                case ExifInterface.ORIENTATION_ROTATE_180: return 180;
                case ExifInterface.ORIENTATION_ROTATE_270: return 270;
                default: return 0;
            }
        } catch (IOException e) {
            return 0;
        }
    }
}
