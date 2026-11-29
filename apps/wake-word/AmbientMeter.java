package cn.local.sharpwake;

import android.content.Context;
import android.content.Intent;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;

final class AmbientMeter {
    private static final String PERMISSION = "cn.local.sharpwake.permission.AMBIENT_LEVEL";
    private static final String ACTION = "cn.local.sharpwake.AMBIENT_LEVEL";
    private static final int WINDOW_SAMPLES = Microphone.RATE / 2;
    private final Context context;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private int samples;
    private double squares;
    private boolean published;
    private int latest;
    private long sampledAt;

    private final Runnable send = new Runnable() {
        @Override public void run() {
            final int rms;
            final long time;
            synchronized (AmbientMeter.this) {
                rms = latest;
                time = sampledAt;
            }
            Intent event = new Intent(ACTION).setPackage("cn.local.sharpdashboard")
                    .addFlags(Intent.FLAG_RECEIVER_REGISTERED_ONLY);
            event.putExtra("rms", rms);
            event.putExtra("time", time);
            context.sendBroadcast(event, PERMISSION);
        }
    };

    AmbientMeter(Context context) {
        this.context = context.getApplicationContext();
    }

    void add(double meanSquare, int count) {
        squares += meanSquare * count;
        samples += count;
        if (samples < WINDOW_SAMPLES) return;
        publish((int) Math.round(Math.sqrt(squares / samples)));
        published = true;
        samples = 0;
        squares = 0;
    }

    void pause() {
        samples = 0;
        squares = 0;
        if (published) {
            published = false;
            publish(-1);
        }
    }

    private synchronized void publish(int rms) {
        latest = rms;
        sampledAt = SystemClock.elapsedRealtime();
        handler.removeCallbacks(send);
        handler.post(send);
    }
}
