package cn.local.sharpdashboard;

final class ExitTaps {
    static final long MAX_GAP_MILLIS = 1500L;
    private static final int EXIT_COUNT = 10;
    private int count;
    private long lastTap;

    boolean tap(long time) {
        if (time < lastTap || time - lastTap > MAX_GAP_MILLIS) count = 0;
        lastTap = time;
        return ++count >= EXIT_COUNT;
    }

    void reset() {
        count = 0;
        lastTap = 0;
    }
}
