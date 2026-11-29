package cn.local.sharpdashboard;

import android.net.LocalSocket;
import android.net.LocalSocketAddress;
import android.os.Handler;
import android.os.SystemClock;
import java.io.IOException;

final class NavigationLock {
    private static final String SOCKET = "zsk.sharp.dashboard-navigation.v1";
    private static final long HEARTBEAT_MILLIS = 1500L;
    private final Handler handler = new Handler();
    private Lease lease;

    private final Runnable renew = new Runnable() {
        @Override public void run() {
            if (lease == null) return;
            lease.validUntil = SystemClock.uptimeMillis() + HEARTBEAT_MILLIS * 2;
            handler.postDelayed(this, HEARTBEAT_MILLIS);
        }
    };

    void setActive(boolean active) {
        if (active && lease == null) {
            lease = new Lease();
            renew.run();
            lease.start();
        } else if (!active && lease != null) {
            handler.removeCallbacks(renew);
            lease.cancel();
            lease = null;
        }
    }

    private static final class Lease extends Thread {
        private volatile boolean stopped;
        private volatile long validUntil;
        private LocalSocket socket;

        Lease() {
            super("DashboardNavigationLock");
        }

        synchronized void cancel() {
            stopped = true;
            close(socket);
            interrupt();
        }

        @Override public void run() {
            while (!stopped) {
                LocalSocket connection = new LocalSocket();
                synchronized (this) {
                    if (stopped) return;
                    socket = connection;
                }
                try {
                    connection.connect(new LocalSocketAddress(SOCKET));
                    if (connection.getPeerCredentials().getUid() != 0) return;
                    while (!stopped && SystemClock.uptimeMillis() < validUntil) {
                        connection.getOutputStream().write(1);
                        Thread.sleep(HEARTBEAT_MILLIS);
                    }
                } catch (IOException ignored) {
                    // The system service can start after the dashboard at boot.
                } catch (InterruptedException ignored) {
                    return;
                } finally {
                    close(connection);
                    synchronized (this) {
                        socket = null;
                    }
                }
                if (stopped) return;
                SystemClock.sleep(HEARTBEAT_MILLIS);
            }
        }

        private static void close(LocalSocket connection) {
            if (connection == null) return;
            try {
                connection.close();
            } catch (IOException ignored) {
            }
        }
    }
}
