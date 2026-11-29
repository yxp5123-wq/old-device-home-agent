package cn.local.sharpdashboard;

final class EnvironmentScale {
    static final int UNAVAILABLE = -1;
    static final int GREEN = 0;
    static final int YELLOW = 1;
    static final int RED = 2;

    static final int TV_REFERENCE_RMS = 92;
    static final int LOUD_REFERENCE_RMS = 276;
    private static final double LOG_SPAN = Math.log((double) LOUD_REFERENCE_RMS / TV_REFERENCE_RMS);

    static int soundIndex(int rms) {
        if (rms < 0) return UNAVAILABLE;
        if (rms == 0) return 0;
        double relative = Math.log((double) rms / TV_REFERENCE_RMS);
        double slope = relative < 0d ? 11d : 30d / LOG_SPAN;
        double position = 30d + slope * relative;
        return Math.max(0, Math.min(100, (int) Math.floor(position)));
    }

    static int soundBand(int index) {
        if (index < 0) return UNAVAILABLE;
        return index >= 60 ? RED : index >= 30 ? YELLOW : GREEN;
    }

    static int lightBand(int lux) {
        if (lux < 0) return UNAVAILABLE;
        return lux >= 300 ? GREEN : lux >= 100 ? YELLOW : RED;
    }

    private EnvironmentScale() {}
}
