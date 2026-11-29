package cn.local.sharpdashboard;

import android.content.Context;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.text.SimpleDateFormat;
import java.util.Locale;
import java.util.TimeZone;

final class Weather {
    static final TimeZone ZONE = TimeZone.getTimeZone("Asia/Shanghai");
    static final int REFRESH_MINUTES = 30;
    static final String MISSING = "—";
    static final String URL = "https://api.open-meteo.com/v1/forecast"
            + "?latitude=39.9042&longitude=116.4074&timezone=Asia%2FShanghai&forecast_days=7"
            + "&current=temperature_2m,weather_code"
            + "&daily=temperature_2m_max,temperature_2m_min,sunrise,sunset";

    static String format(String pattern, long millis) {
        SimpleDateFormat format = new SimpleDateFormat(pattern, Locale.SIMPLIFIED_CHINESE);
        format.setTimeZone(ZONE);
        return format.format(millis);
    }

    static String read(InputStream input) throws IOException {
        try {
            ByteArrayOutputStream output = new ByteArrayOutputStream();
            byte[] buffer = new byte[4096];
            int count;
            while ((count = input.read(buffer)) != -1) {
                if (output.size() + count > 65536) {
                    throw new IOException("Unexpected response size");
                }
                output.write(buffer, 0, count);
            }
            return output.toString("UTF-8");
        } finally {
            input.close();
        }
    }

    static Result fetch(Context context) throws Exception {
        File ca = new File(context.getCacheDir(), "isrg-roots.pem");
        String pem = read(context.getAssets().open("letsencrypt.pem"));
        FileOutputStream output = new FileOutputStream(ca);
        try {
            output.write(pem.getBytes("UTF-8"));
        } finally {
            output.close();
        }

        // The device's Android TLS provider lacks the current server's cipher suites.
        // Its bundled curl uses OpenSSL and still validates both the chain and hostname.
        Process curl = new ProcessBuilder("/system/bin/curl", "--fail", "--silent", "--show-error",
                "--connect-timeout", "8", "--max-time", "16", "--cacert", ca.getAbsolutePath(), URL)
                .redirectErrorStream(true).start();
        try {
            String payload = read(curl.getInputStream());
            if (curl.waitFor() != 0) {
                throw new IOException(payload.trim());
            }
            return new Result(payload);
        } finally {
            curl.destroy();
        }
    }

    static final class Result {
        final String raw;
        final String measuredAt;
        final long measuredMillis;
        final int code;
        final String temperature;
        final Day[] days;

        Result(String raw) throws Exception {
            this.raw = raw;
            JSONObject root = new JSONObject(raw);
            JSONObject current = root.getJSONObject("current");
            measuredAt = current.getString("time");
            SimpleDateFormat format = new SimpleDateFormat("yyyy-MM-dd'T'HH:mm", Locale.US);
            format.setTimeZone(ZONE);
            format.setLenient(false);
            measuredMillis = format.parse(measuredAt).getTime();
            code = current.optInt("weather_code", -1);
            temperature = rounded(current.optDouble("temperature_2m"));

            JSONObject daily = root.getJSONObject("daily");
            JSONArray dates = daily.getJSONArray("time");
            if (dates.length() < 6) {
                throw new JSONException("Incomplete forecast");
            }
            JSONArray lows = daily.optJSONArray("temperature_2m_min");
            days = new Day[dates.length()];
            for (int i = 0; i < dates.length(); i++) {
                days[i] = new Day(dates.getString(i),
                        lows == null ? MISSING : rounded(lows.optDouble(i)),
                        rounded(daily.getJSONArray("temperature_2m_max").optDouble(i)),
                        clock(daily.getJSONArray("sunrise").optString(i)),
                        clock(daily.getJSONArray("sunset").optString(i)));
            }
        }

        int dayIndex(String today) {
            for (int i = 0; i < days.length; i++) {
                if (days[i].date.equals(today)) {
                    return i;
                }
            }
            return -1;
        }
    }

    static final class Day {
        final String date;
        final String range;
        final String sunrise;
        final String sunset;

        Day(String date, String low, String high, String sunrise, String sunset) {
            this.date = date;
            this.range = range(low, high);
            this.sunrise = sunrise;
            this.sunset = sunset;
        }
    }

    private static String clock(String value) {
        return value.length() >= 16 ? value.substring(11, 16) : "";
    }

    static String range(String low, String high) {
        return MISSING.equals(low) || MISSING.equals(high) ? MISSING : low + (high.startsWith("−") ? "~" : "–") + high + "°";
    }

    private static String rounded(double value) {
        return Double.isNaN(value) || Double.isInfinite(value) ? MISSING : Long.toString(Math.round(value)).replace('-', '−');
    }

    static int icon(int code) {
        if (code < 0) return -1;
        if (code == 0) return 0;
        if (code < 3) return 1;
        if (code == 3) return 2;
        if (code == 45 || code == 48) return 3;
        if ((code >= 71 && code <= 77) || code == 85 || code == 86) return 5;
        if (code >= 95) return 6;
        return 4;
    }

    static String description(int code) {
        switch (icon(code)) {
            case 0: return "晴";
            case 1: return "云";
            case 2: return "阴";
            case 3: return "雾";
            case 4: return "雨";
            case 5: return "雪";
            case 6: return "雷";
            default: return "";
        }
    }
}
