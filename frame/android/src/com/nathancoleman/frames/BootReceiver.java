package com.nathancoleman.frames;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/** Starts the frame after boot, in case the vendor launcher is still the home screen. */
public final class BootReceiver extends BroadcastReceiver {
    @Override
    public void onReceive(Context context, Intent intent) {
        if (!Intent.ACTION_BOOT_COMPLETED.equals(intent.getAction())) return;
        context.startService(new Intent(context, FrameService.class));
        Intent ui = new Intent(context, MainActivity.class);
        ui.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        context.startActivity(ui);
    }
}
