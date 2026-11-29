package cn.local.sharpwake;

import android.net.LocalSocket;
import android.net.LocalSocketAddress;
import android.util.Log;
import java.io.IOException;

final class LampController {
    static final int OFF = 0;
    static final int STANDBY = 1;
    static final int WHITE = 2;
    static final int CAPTURE = 3;
    static final int PLAYBACK = 4;
    private LocalSocket socket;
    private boolean reported;

    boolean set(int state) {
        try {
            if (socket == null) {
                socket = new LocalSocket();
                socket.connect(new LocalSocketAddress("zsk.sharp.surface.v1"));
                socket.setSoTimeout(1500);
            }
            socket.getOutputStream().write(state);
            if (socket.getInputStream().read() != 1) {
                throw new IOException("surface command " + state);
            }
            reported = false;
            return true;
        } catch (IOException e) {
            if (!reported) Log.w("SharpWake", "SURFACE_UNAVAILABLE " + e.getMessage());
            reported = true;
            close();
            return false;
        }
    }

    void close() {
        if (socket == null) return;
        try { socket.close(); } catch (IOException ignored) {}
        socket = null;
    }
}
