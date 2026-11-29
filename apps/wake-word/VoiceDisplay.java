package cn.local.sharpwake;

import android.app.Activity;
import android.app.KeyguardManager;
import android.content.Context;
import android.content.Intent;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.RectF;
import android.graphics.Typeface;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.util.Log;
import android.view.Gravity;
import android.view.View;
import android.view.WindowManager;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.lang.ref.WeakReference;

public final class VoiceDisplay extends Activity {
    private static final int BACKGROUND = 0xff101d2b;
    private static final int TEXT = 0xfff4f7fa;
    private static final int LISTEN_COLOR = 0xff7ce6d9;
    private static final int PLAY_COLOR = 0xffa8baff;
    private static final int IDLE_COLOR = 0xff446281;
    private static final String TAG = "SharpWake";

    private enum Stage {
        WAKE("已唤醒"), LISTEN("正在听"), WAIT("准备回答"), PLAY("正在播放"), END("已结束");
        final String label;
        Stage(String label) { this.label = label; }
    }

    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static WeakReference<VoiceDisplay> display = new WeakReference<VoiceDisplay>(null);
    private static boolean visible;
    private static Stage stage = Stage.WAKE;
    private static volatile double inputLevel;

    private TextView status;
    private Bars bars;

    static void show(Context context) {
        final Context app = context.getApplicationContext();
        MAIN.post(new Runnable() {
            @Override public void run() {
                visible = true;
                stage = Stage.WAKE;
                inputLevel = 0;
                try {
                    app.startActivity(new Intent(app, VoiceDisplay.class)
                            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK
                                    | Intent.FLAG_ACTIVITY_CLEAR_TOP
                                    | Intent.FLAG_ACTIVITY_SINGLE_TOP));
                } catch (RuntimeException e) {
                    visible = false;
                    Log.w(TAG, "VOICE_DISPLAY_LAUNCH_FAILED", e);
                }
            }
        });
    }

    static void listening() { displayStage(Stage.LISTEN); }
    static void processing() { displayStage(Stage.WAIT); }
    static void speaking() { displayStage(Stage.PLAY); }
    static void ended() { displayStage(Stage.END); }

    static void level(double rms) {
        inputLevel = Math.max(0, Math.min(rms, Short.MAX_VALUE));
    }

    static void hide() {
        MAIN.post(new Runnable() {
            @Override public void run() {
                if (!visible) return;
                visible = false;
                inputLevel = 0;
                VoiceDisplay current = display.get();
                if (current != null) current.finish();
                Log.i(TAG, "VOICE_DISPLAY_HIDDEN");
            }
        });
    }

    private static void displayStage(final Stage next) {
        MAIN.post(new Runnable() {
            @Override public void run() {
                if (!visible || stage == next) return;
                stage = next;
                VoiceDisplay current = display.get();
                if (current != null && !current.isFinishing()) current.render();
                Log.i(TAG, "VOICE_DISPLAY_" + stage.name());
            }
        });
    }

    @Override protected void onCreate(Bundle savedState) {
        super.onCreate(savedState);
        if (!visible) {
            finish();
            return;
        }
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED
                | WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON
                | WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON
                | WindowManager.LayoutParams.FLAG_FULLSCREEN);
        LinearLayout layout = new LinearLayout(this);
        layout.setOrientation(LinearLayout.VERTICAL);
        layout.setGravity(Gravity.CENTER);
        layout.setBackgroundColor(BACKGROUND);
        layout.setPadding(dp(12), dp(12), dp(12), dp(12));

        status = new TextView(this);
        status.setTextColor(TEXT);
        status.setTypeface(Typeface.create("sans-serif", Typeface.BOLD));
        status.setTextSize(48);
        status.setGravity(Gravity.CENTER);
        layout.addView(status, new LinearLayout.LayoutParams(-1, -2));

        bars = new Bars();
        bars.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        int displayHeight = getResources().getDisplayMetrics().heightPixels;
        LinearLayout.LayoutParams graphic = new LinearLayout.LayoutParams(-1, displayHeight * 2 / 5);
        graphic.topMargin = dp(16);
        layout.addView(bars, graphic);

        setContentView(layout);
        fullScreen();
        display = new WeakReference<VoiceDisplay>(this);
        render();
        Log.i(TAG, "VOICE_DISPLAY_VISIBLE");
    }

    @Override protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        if (visible) render(); else finish();
    }

    @Override public void onWindowFocusChanged(boolean focused) {
        super.onWindowFocusChanged(focused);
        if (focused && visible) {
            fullScreen();
            MAIN.postDelayed(new Runnable() {
                @Override public void run() {
                    if (visible && hasWindowFocus() && !isFinishing()) fullScreen();
                }
            }, 250);
        }
    }

    private void fullScreen() {
        KeyguardManager guard = (KeyguardManager)getSystemService(KEYGUARD_SERVICE);
        if (!guard.isKeyguardSecure() && !guard.inKeyguardRestrictedInputMode()) {
            getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED);
        }
        getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_FULLSCREEN
                | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION | View.SYSTEM_UI_FLAG_LAYOUT_STABLE
                | View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION | View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN);
    }

    @Override protected void onDestroy() {
        if (display.get() == this) display.clear();
        super.onDestroy();
    }

    private void render() {
        status.setText(stage.label);
        bars.invalidate();
    }

    private int dp(float value) {
        return (int) (value * getResources().getDisplayMetrics().density + 0.5f);
    }

    private final class Bars extends View {
        private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final RectF bar = new RectF();
        private final float[] envelope = {0.35f, 0.53f, 0.73f, 0.94f, 1f, 0.94f, 0.73f, 0.53f, 0.35f};
        private float smoothedLevel;

        Bars() { super(VoiceDisplay.this); }

        @Override protected void onDraw(Canvas canvas) {
            boolean listening = stage == Stage.LISTEN;
            boolean playing = stage == Stage.PLAY;
            float target = listening ? (float) Math.min(1, Math.log1p(inputLevel / 8) / 4) : 0;
            smoothedLevel += (target - smoothedLevel) * (target > smoothedLevel ? 0.63f : 0.27f);
            paint.setColor(listening ? LISTEN_COLOR : playing ? PLAY_COLOR : IDLE_COLOR);
            float spacing = getWidth() * 0.82f / (envelope.length - 1);
            float first = getWidth() / 2f - spacing * (envelope.length - 1) / 2;
            float center = getHeight() / 2f;
            float width = getWidth() * 0.025f;
            double phase = SystemClock.uptimeMillis() / 125.0;
            for (int i=0;i<envelope.length;i++) {
                float level = playing ? (float) (0.45 + 0.31 * Math.sin(phase - i * 0.75)) : smoothedLevel;
                float height = dp(2) + getHeight() * 0.35f * envelope[i] * level;
                float x = first + spacing * i;
                bar.set(x - width, center - height, x + width, center + height);
                canvas.drawRoundRect(bar, width, width, paint);
            }
            if ((listening || playing) && isShown()) postInvalidateDelayed(40);
        }
    }
}
