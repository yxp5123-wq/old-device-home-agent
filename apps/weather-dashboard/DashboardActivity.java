package cn.local.sharpdashboard;

import android.app.Activity;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.SharedPreferences;
import android.hardware.Sensor;
import android.hardware.SensorEvent;
import android.hardware.SensorEventListener;
import android.hardware.SensorManager;
import android.os.BatteryManager;
import android.os.Bundle;
import android.os.Handler;
import android.os.SystemClock;
import android.util.Log;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewConfiguration;
import android.view.WindowManager;

public final class DashboardActivity extends Activity implements SensorEventListener {
    private static final String TAG = "SharpDashboard";
    private static final String SOUND_PERMISSION = "cn.local.sharpwake.permission.AMBIENT_LEVEL";
    private static final String SOUND_ACTION = "cn.local.sharpwake.AMBIENT_LEVEL";
    private static final long SOUND_TIMEOUT_MILLIS = 1600L;
    private static final long VOICE_CHECK_MILLIS = 15000L;
    private static final String VOICE_PACKAGE = "cn.local.sharpwake";
    private static final String VOICE_CONTROL = VOICE_PACKAGE + ".DashboardVoiceReceiver";
    private final long voiceSession = SystemClock.elapsedRealtimeNanos();
    private long lastSoundSample;
    private static final long MINUTE = 60000L;
    private static final int LAYOUT_FLAGS = View.SYSTEM_UI_FLAG_LAYOUT_STABLE
            | View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION;
    private static final long NAVIGATION_TIMEOUT_MILLIS = ExitTaps.MAX_GAP_MILLIS + 200L;
    private final ExitTaps exitTaps = new ExitTaps();
    private final NavigationLock navigationLock = new NavigationLock();
    private boolean navigationHidden;
    private boolean trackingTap;
    private float tapX;
    private float tapY;
    private int touchSlop;
    private final Handler handler = new Handler();
    private DashboardLayout layout;
    private SensorManager sensors;
    private SharedPreferences cache;
    private SharedPreferences ambientLightCache;
    private int lastLight = EnvironmentScale.UNAVAILABLE;
    private Weather.Result weather;
    private long nextFetch;
    private boolean fetching;
    private boolean fetchFailed;
    private boolean visible;
    private boolean night;
    private float lux = Float.NaN;
    private float brightness = -1f;

    private final Runnable clockTick = new Runnable() {
        @Override public void run() {
            refreshScreen();
            handler.postDelayed(this, MINUTE - System.currentTimeMillis() % MINUTE + 40L);
        }
    };
    private final Runnable hideNavigation = new Runnable() {
        @Override public void run() {
            if (visible && hasWindowFocus()) {
                getWindow().getDecorView().setSystemUiVisibility(LAYOUT_FLAGS | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION);
            }
        }
    };
    private final Runnable rememberLight = new Runnable() {
        @Override public void run() {
            if (lastLight >= 0 && ambientLightCache.getInt("last_lux", EnvironmentScale.UNAVAILABLE) != lastLight) {
                ambientLightCache.edit().putInt("last_lux", lastLight).apply();
            }
        }
    };
    private final Runnable checkVoice = new Runnable() {
        @Override public void run() {
            if (!visible || isFinishing()) return;
            if (SystemClock.elapsedRealtime() - lastSoundSample >= SOUND_TIMEOUT_MILLIS) {
                requestVoice("DASHBOARD_ENSURE");
            }
            handler.postDelayed(this, VOICE_CHECK_MILLIS);
        }
    };

    private final Runnable expireSound = new Runnable() {
        @Override public void run() {
            layout.setSound(EnvironmentScale.UNAVAILABLE);
        }
    };
    private final BroadcastReceiver deviceChanges = new BroadcastReceiver() {
        @Override public void onReceive(Context context, Intent intent) {
            if (!visible) return;
            if (Intent.ACTION_BATTERY_CHANGED.equals(intent.getAction())) {
                int level = intent.getIntExtra(BatteryManager.EXTRA_LEVEL, -1);
                int scale = intent.getIntExtra(BatteryManager.EXTRA_SCALE, 100);
                boolean plugged = intent.getIntExtra(BatteryManager.EXTRA_PLUGGED, 0) != 0;
                layout.setBattery(level < 0 || scale <= 0 ? -1 : Math.min(100, Math.round(level * 100f / scale)),
                        plugged);
            } else {
                refreshScreen();
            }
        }
    };
    private final BroadcastReceiver soundChanges = new BroadcastReceiver() {
        @Override public void onReceive(Context context, Intent intent) {
            if (!visible) return;
            long age = SystemClock.elapsedRealtime() - intent.getLongExtra("time", 0);
            if (age < 0 || age >= SOUND_TIMEOUT_MILLIS) return;
            int index = EnvironmentScale.soundIndex(intent.getIntExtra("rms", -1));
            handler.removeCallbacks(expireSound);
            layout.setSound(index);
            if (index >= 0) {
                lastSoundSample = intent.getLongExtra("time", 0);
                handler.postDelayed(expireSound, SOUND_TIMEOUT_MILLIS - age);
            }
        }
    };

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        ScreenWake.forStartup(this);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON
                | WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED
                | WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON);
        layout = new DashboardLayout(this);
        setContentView(layout);
        touchSlop = ViewConfiguration.get(this).getScaledTouchSlop();
        getWindow().getDecorView().setOnSystemUiVisibilityChangeListener(
                new View.OnSystemUiVisibilityChangeListener() {
                    @Override public void onSystemUiVisibilityChange(int flags) {
                        boolean wasHidden = navigationHidden;
                        navigationHidden = (flags & View.SYSTEM_UI_FLAG_HIDE_NAVIGATION) != 0;
                        if (navigationHidden || !visible || !hasWindowFocus()) return;
                        if (wasHidden) {
                            // Jelly Bean handles the first touch in the system navigation window.
                            registerExitTap(SystemClock.uptimeMillis());
                            getWindow().getDecorView().setSystemUiVisibility(LAYOUT_FLAGS | View.SYSTEM_UI_FLAG_LOW_PROFILE);
                        }
                        scheduleNavigationHide();
                    }
                });
        sensors = (SensorManager) getSystemService(SENSOR_SERVICE);
        ambientLightCache = getSharedPreferences("ambient-light", MODE_PRIVATE);
        lastLight = ambientLightCache.getInt("last_lux", EnvironmentScale.UNAVAILABLE);
        layout.setLight(lastLight);
        cache = getSharedPreferences("weather", MODE_PRIVATE);
        String saved = cache.getString("forecast", null);
        if (saved != null) {
            try {
                weather = new Weather.Result(saved);
            } catch (Exception error) {
                Log.w(TAG, "Could not read cached forecast", error);
            }
        }
    }

    @Override protected void onResume() {
        super.onResume();
        visible = true;
        navigationLock.setActive(hasWindowFocus());
        lux = Float.NaN;
        brightness = -1f;
        IntentFilter deviceEvents = new IntentFilter(Intent.ACTION_TIME_CHANGED);
        deviceEvents.addAction(Intent.ACTION_BATTERY_CHANGED);
        registerReceiver(deviceChanges, deviceEvents);
        registerReceiver(soundChanges, new IntentFilter(SOUND_ACTION), SOUND_PERMISSION, null);
        layout.setSound(EnvironmentScale.UNAVAILABLE);
        lastSoundSample = 0L;
        requestVoice("DASHBOARD_ENSURE");
        handler.postDelayed(checkVoice, VOICE_CHECK_MILLIS);
        Sensor light = sensors.getDefaultSensor(Sensor.TYPE_LIGHT);
        if (light != null) {
            sensors.registerListener(this, light, SensorManager.SENSOR_DELAY_NORMAL);
        }
        clockTick.run();
    }

    @Override protected void onPause() {
        visible = false;
        navigationLock.setActive(false);
        handler.removeCallbacks(checkVoice);
        resetExitGesture();
        handler.removeCallbacks(clockTick);
        handler.removeCallbacks(hideNavigation);
        handler.removeCallbacks(expireSound);
        handler.removeCallbacks(rememberLight);
        rememberLight.run();
        unregisterReceiver(deviceChanges);
        unregisterReceiver(soundChanges);
        sensors.unregisterListener(this);
        super.onPause();
    }

    @Override public void onWindowFocusChanged(boolean focused) {
        super.onWindowFocusChanged(focused);
        navigationLock.setActive(focused && visible && !isFinishing());
        if (focused) {
            handler.removeCallbacks(hideNavigation);
            hideNavigation.run();
        } else {
            resetExitGesture();
        }
    }

    @Override public boolean dispatchTouchEvent(MotionEvent event) {
        switch (event.getActionMasked()) {
            case MotionEvent.ACTION_DOWN:
                trackingTap = true;
                tapX = event.getX();
                tapY = event.getY();
                break;
            case MotionEvent.ACTION_MOVE:
                if (trackingTap && movedTooFar(event)) {
                    trackingTap = false;
                    exitTaps.reset();
                }
                break;
            case MotionEvent.ACTION_UP:
                if (trackingTap && !movedTooFar(event)
                        && event.getEventTime() - event.getDownTime() < ViewConfiguration.getLongPressTimeout()) {
                    registerExitTap(event.getEventTime());
                } else if (trackingTap) {
                    exitTaps.reset();
                }
                trackingTap = false;
                scheduleNavigationHide();
                break;
            case MotionEvent.ACTION_POINTER_DOWN:
            case MotionEvent.ACTION_CANCEL:
                trackingTap = false;
                exitTaps.reset();
                break;
        }
        return true;
    }

    @Override public void onBackPressed() {
        exitTaps.reset();
        scheduleNavigationHide();
    }

    private boolean movedTooFar(MotionEvent event) {
        return Math.abs(event.getX() - tapX) > touchSlop || Math.abs(event.getY() - tapY) > touchSlop;
    }

    private void scheduleNavigationHide() {
        if (isFinishing()) return;
        handler.removeCallbacks(hideNavigation);
        handler.postDelayed(hideNavigation, NAVIGATION_TIMEOUT_MILLIS);
    }

    private void registerExitTap(long time) {
        if (visible && !isFinishing() && exitTaps.tap(time)) {
            Log.i(TAG, "Exiting after ten taps");
            navigationLock.setActive(false);
            requestVoice("DASHBOARD_RELEASE");
            finish();
        }
    }

    private void requestVoice(String action) {
        Intent request = new Intent(VOICE_PACKAGE + "." + action)
                .setClassName(VOICE_PACKAGE, VOICE_CONTROL)
                .addFlags(Intent.FLAG_INCLUDE_STOPPED_PACKAGES)
                .putExtra("dashboard_session", voiceSession);
        sendBroadcast(request);
    }

    private void resetExitGesture() {
        trackingTap = false;
        navigationHidden = false;
        exitTaps.reset();
    }

    private void refreshScreen() {
        long now = System.currentTimeMillis();
        String today = Weather.format("yyyy-MM-dd", now);
        String time = Weather.format("HH:mm", now);
        int index = weather == null ? -1 : weather.dayIndex(today);
        Weather.Day day = index >= 0 ? weather.days[index] : null;
        night = isNight(time, day);
        boolean hasCurrent = weather != null
                && now - weather.measuredMillis >= -MINUTE
                && now - weather.measuredMillis <= 120 * MINUTE;
        layout.render(now, night, weather, index, hasCurrent, fetchFailed);
        updateBrightness();
        if (!fetching && SystemClock.elapsedRealtime() >= nextFetch) fetchWeather();
    }

    static boolean isNight(String time, Weather.Day day) {
        String sunrise = day == null || day.sunrise.isEmpty() ? "08:00" : day.sunrise;
        String sunset = day == null || day.sunset.isEmpty() ? "20:00" : day.sunset;
        return time.compareTo(sunrise) < 0 || time.compareTo(sunset) >= 0;
    }

    private void fetchWeather() {
        fetching = true;
        final Context context = getApplicationContext();
        new Thread(new Runnable() {
            @Override public void run() {
                try {
                    final Weather.Result result = Weather.fetch(context);
                    cache.edit().putString("forecast", result.raw).apply();
                    handler.post(new Runnable() {
                        @Override public void run() {
                            weather = result;
                            finishWeatherFetch(false);
                            Log.i(TAG, "Forecast loaded " + result.measuredAt + " days=" + result.days.length);
                        }
                    });
                } catch (Exception error) {
                    Log.w(TAG, "Forecast refresh failed", error);
                    handler.post(new Runnable() {
                        @Override public void run() {
                            finishWeatherFetch(true);
                        }
                    });
                }
            }
        }, "weather-download").start();
    }

    private void finishWeatherFetch(boolean failed) {
        fetching = false;
        fetchFailed = failed;
        nextFetch = SystemClock.elapsedRealtime() + (failed ? 3 : Weather.REFRESH_MINUTES) * MINUTE;
        if (visible) refreshScreen();
    }

    static float brightnessFor(float lux, boolean night) {
        if (Float.isNaN(lux)) return night ? 0.08f : 0.26f;
        float fraction = (float) Math.min(1d, Math.log10(1d + lux) / Math.log10(2001d));
        return night ? Math.min(0.42f, 0.045f + 0.375f * fraction) : 0.08f + 0.92f * fraction;
    }

    private void updateBrightness() {
        float target = brightnessFor(lux, night);
        if (Math.abs(target - brightness) < 0.014f) return;
        brightness = target;
        WindowManager.LayoutParams params = getWindow().getAttributes();
        params.screenBrightness = brightness;
        getWindow().setAttributes(params);
        Log.i(TAG, "Brightness " + Math.round(brightness * 100f) + "% lux=" + lux + " night=" + night);
    }

    @Override public void onSensorChanged(SensorEvent event) {
        if (!visible || event.values.length == 0) return;
        float reading = event.values[0];
        if (reading >= 0f && !Float.isInfinite(reading)) {
            int measuredLight = Math.round(reading);
            if (measuredLight != lastLight) {
                lastLight = measuredLight;
                layout.setLight(lastLight);
                handler.removeCallbacks(rememberLight);
                handler.postDelayed(rememberLight, 1200L);
            }
            boolean first = Float.isNaN(lux);
            lux = first ? reading : 0.3f * lux + 0.7f * reading;
            if (first) Log.i(TAG, "Light sensor " + event.sensor.getName() + " lux=" + reading);
            updateBrightness();
        }
    }

    @Override public void onAccuracyChanged(Sensor sensor, int accuracy) {}
}
