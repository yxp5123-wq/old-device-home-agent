package cn.local.sharpwake;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

public final class DashboardVoiceReceiver extends BroadcastReceiver {
    @Override public void onReceive(Context context, Intent request) {
        String action = request.getAction();
        final String serviceAction;
        if ("cn.local.sharpwake.DASHBOARD_ENSURE".equals(action)) {
            serviceAction = "DASHBOARD_ENSURE";
        } else if ("cn.local.sharpwake.DASHBOARD_RELEASE".equals(action)) {
            serviceAction = "DASHBOARD_RELEASE";
        } else {
            return;
        }
        long session = request.getLongExtra("dashboard_session", 0L);
        if (session > 0L) {
            context.startService(new Intent(context, WakeService.class)
                    .setAction(serviceAction)
                    .putExtra("dashboard_session", session));
        }
    }
}
