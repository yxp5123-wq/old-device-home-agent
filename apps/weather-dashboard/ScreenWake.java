package cn.local.sharpdashboard;

import android.content.Context;
import android.os.PowerManager;
import android.util.Log;

final class ScreenWake {
    static void forStartup(Context context) {
        PowerManager power = (PowerManager) context.getSystemService(Context.POWER_SERVICE);
        if (power.isScreenOn()) return;

        // Wake before Sharp's landscape transition. The window holds the display once drawn.
        PowerManager.WakeLock wake = power.newWakeLock(
                PowerManager.SCREEN_BRIGHT_WAKE_LOCK | PowerManager.ACQUIRE_CAUSES_WAKEUP,
                "SharpDashboard:startup");
        wake.acquire(30000L);
        Log.i("SharpDashboard", "Waking display for startup");
    }

    private ScreenWake() {}
}
