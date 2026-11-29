package cn.local.sharpdashboard;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.RectF;
import android.graphics.Typeface;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;

import java.util.ArrayList;

final class DashboardLayout extends ViewGroup {
    private static final int DAY_BG = 0xfff8f8f3;
    private static final int DAY_TEXT = 0xff151515;
    private static final int NIGHT_BG = 0xff282b2e;
    private static final int NIGHT_TEXT = 0xfffcf3dc;
    private static final Typeface NUMBERS = Typeface.create("sans-serif-condensed", Typeface.BOLD);
    private static final Typeface TEXT = Typeface.create("sans-serif", Typeface.BOLD);
    private static final int WEATHER_LEFT = 579;
    private static final int WEATHER_WIDTH = 370;

    private final ArrayList<Slot> slots = new ArrayList<Slot>();
    private final Paint rule = new Paint();
    private final TextView date;
    private final TextView weekday;
    private final TextView clock;
    private final TextView battery;
    private final TextView light;
    private final TextView sound;
    private final StatusMark plug;
    private final TextView batteryLabel;
    private final TextView lightLabel;
    private final TextView soundLabel;
    private int lightLevel = EnvironmentScale.UNAVAILABLE;
    private int soundLevel = EnvironmentScale.UNAVAILABLE;
    private final TextView currentTemperature;
    private final TextView currentCondition;
    private final TextView todayRange;
    private final TextView credit;
    private final WeatherIcon currentIcon;
    private float sx = 1f;
    private float sy = 1f;
    private float textScale = -1f;
    private boolean night;

    DashboardLayout(Context context) {
        super(context);
        setWillNotDraw(false);

        date = text(28, 13, 314, 127, 126, NUMBERS, Gravity.CENTER_HORIZONTAL);
        weekday = text(350, 19, 185, 122, 92, TEXT, Gravity.CENTER_HORIZONTAL);
        weekday.getPaint().setFakeBoldText(true);
        clock = text(12, 114, 545, 230, 243, NUMBERS, Gravity.CENTER_HORIZONTAL);

        battery = text(18, 371, 169, 117, 100, NUMBERS, Gravity.CENTER_HORIZONTAL);
        light = text(198, 371, 169, 117, 100, NUMBERS, Gravity.CENTER_HORIZONTAL);
        sound = text(378, 371, 169, 117, 100, NUMBERS, Gravity.CENTER_HORIZONTAL);

        batteryLabel = text(18, 489, 169, 40, 30, TEXT, Gravity.CENTER_HORIZONTAL);
        lightLabel = text(198, 489, 169, 40, 30, TEXT, Gravity.CENTER_HORIZONTAL);
        soundLabel = text(378, 489, 169, 40, 30, TEXT, Gravity.CENTER_HORIZONTAL);
        batteryLabel.setText("电量");
        lightLabel.setText("光照 lx");
        soundLabel.setText("声强");

        plug = new StatusMark(context);
        locate(plug, 139, 496, 21, 23, 0f);
        plug.setVisibility(INVISIBLE);
        setBattery(-1, false);
        setLight(EnvironmentScale.UNAVAILABLE);
        setSound(EnvironmentScale.UNAVAILABLE);

        currentTemperature = text(WEATHER_LEFT, 14, WEATHER_WIDTH, 192, 210,
                NUMBERS, Gravity.CENTER_HORIZONTAL);
        currentCondition = text(595, 226, 181, 113, 112, TEXT, Gravity.CENTER_HORIZONTAL);
        currentCondition.getPaint().setFakeBoldText(true);
        currentIcon = new WeatherIcon(context);
        locate(currentIcon, 783, 217, 130, 130, 0f);
        todayRange = text(WEATHER_LEFT, 361, WEATHER_WIDTH, 155, 156,
                NUMBERS, Gravity.CENTER_HORIZONTAL);

        credit = text(WEATHER_LEFT, 519, WEATHER_WIDTH, 19, 14, Typeface.DEFAULT, Gravity.RIGHT);
        credit.setText("Open-Meteo");
    }

    private TextView text(int x, int y, int w, int h, float size, Typeface font, int gravity) {
        TextView view = createText(font, gravity);
        locate(view, x, y, w, h, size);
        return view;
    }

    private TextView createText(Typeface font, int gravity) {
        TextView view = new TextView(getContext());
        view.setGravity(Gravity.CENTER_VERTICAL | gravity);
        view.setIncludeFontPadding(false);
        view.setSingleLine(true);
        view.setTypeface(font);
        return view;
    }

    private void locate(View view, int x, int y, int w, int h, float size) {
        slots.add(new Slot(view, new RectF(x, y, x + w, y + h), size));
        addView(view);
    }

    void render(long now, boolean night, Weather.Result data, int todayIndex,
            boolean hasCurrent, boolean fetchFailed) {
        this.night = night;
        int color = night ? NIGHT_TEXT : DAY_TEXT;
        set(date, Weather.format("M/dd", now), color);
        set(weekday, Weather.format("EEE", now), color);
        set(clock, Weather.format("HH:mm", now), color);
        battery.setTextColor(color);
        batteryLabel.setTextColor(color);
        lightLabel.setTextColor(color);
        soundLabel.setTextColor(color);
        plug.setColor(color);
        setLight(lightLevel);
        setSound(soundLevel);

        Weather.Day today = todayIndex >= 0 ? data.days[todayIndex] : null;
        String temperature = hasCurrent ? data.temperature : Weather.MISSING;
        set(currentTemperature, Weather.MISSING.equals(temperature) ? temperature : temperature + "°", color);
        int currentCode = hasCurrent ? data.code : -1;
        set(currentCondition, Weather.description(currentCode), color);
        currentIcon.setWeather(currentCode, night);
        set(todayRange, today == null ? Weather.MISSING : today.range, color);

        String footer = data == null ? (fetchFailed ? "天气待更新" : "正在更新")
                : !hasCurrent ? "当前天气待更新" : "";
        set(credit, footer.isEmpty() ? "Open-Meteo" : footer + "  ·  Open-Meteo", color);
        for (Slot slot : slots) fitText(slot, slot.view.getMeasuredWidth());
        invalidate();
    }

    void setBattery(int percentage, boolean plugged) {
        set(battery, percentage < 0 ? Weather.MISSING : percentage + "%", textColor());
        plug.setVisibility(plugged ? VISIBLE : INVISIBLE);
        plug.setColor(textColor());
    }

    void setLight(int lux) {
        lightLevel = lux;
        set(light, lux < 0 ? Weather.MISSING : Integer.toString(lux),
                bandColor(EnvironmentScale.lightBand(lux)));
    }

    void setSound(int index) {
        soundLevel = index;
        set(sound, index < 0 ? Weather.MISSING : Integer.toString(index),
                bandColor(EnvironmentScale.soundBand(index)));
    }

    private int textColor() {
        return night ? NIGHT_TEXT : DAY_TEXT;
    }

    private int bandColor(int band) {
        switch (band) {
            case EnvironmentScale.GREEN: return night ? 0xff69dc98 : 0xff146139;
            case EnvironmentScale.YELLOW: return night ? 0xffffc85f : 0xff885000;
            case EnvironmentScale.RED: return night ? 0xffff817b : 0xffa5282e;
            default: return night ? 0xff95918d : 0xff747471;
        }
    }

    private static void set(TextView view, String label, int color) {
        if (!label.contentEquals(view.getText())) {
            view.setText(label);
            view.requestLayout();
        }
        if (view.getCurrentTextColor() != color) view.setTextColor(color);
    }

    private void fitText(Slot slot, int width) {
        if (slot.fontSize == 0f || width <= 6 || textScale <= 0f) return;
        TextView view = (TextView) slot.view;
        float preferredSize = slot.fontSize * textScale;
        float naturalWidth = view.getPaint().measureText(view.getText().toString())
                * preferredSize / (view.getTextScaleX() * view.getTextSize());
        float widthRatio = naturalWidth > 0f ? Math.min(1f, (width - 6f) / naturalWidth) : 1f;
        // Preserve the digit shapes when a long reading or temperature range needs extra width.
        float sizeRatio = view == todayRange || view == light
                ? Math.min(1f, widthRatio / 0.84f) : 1f;
        float size = preferredSize * sizeRatio;
        float horizontalScale = widthRatio / sizeRatio;
        if (Math.abs(size - view.getTextSize()) > 0.5f) {
            view.setTextSize(TypedValue.COMPLEX_UNIT_PX, size);
        }
        if (Math.abs(horizontalScale - view.getTextScaleX()) > 0.002f) {
            view.setTextScaleX(horizontalScale);
        }
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int width = MeasureSpec.getSize(widthSpec);
        int height = MeasureSpec.getSize(heightSpec);
        setMeasuredDimension(width, height);
        sx = width / 960f;
        sy = height / 540f;
        textScale = Math.min(sx, sy);
        for (Slot slot : slots) {
            int slotWidth = Math.round(slot.box.width() * sx);
            fitText(slot, slotWidth);
            slot.view.measure(MeasureSpec.makeMeasureSpec(slotWidth, MeasureSpec.EXACTLY),
                    MeasureSpec.makeMeasureSpec(Math.round(slot.box.height() * sy), MeasureSpec.EXACTLY));
        }
    }

    @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
        for (Slot slot : slots) {
            int x = Math.round(slot.box.left * sx);
            int y = Math.round(slot.box.top * sy);
            slot.view.layout(x, y, x + slot.view.getMeasuredWidth(), y + slot.view.getMeasuredHeight());
        }
    }

    @Override protected void onDraw(Canvas canvas) {
        canvas.drawColor(night ? NIGHT_BG : DAY_BG);
        rule.setColor(night ? 0xffaaa79a : 0xff777772);
        canvas.drawRect(559f * sx, 24f * sy, 561f * sx, 526f * sy, rule);
        canvas.drawRect(24f * sx, 350f * sy, 949f * sx, 353f * sy, rule);
    }

    private static final class Slot {
        final View view;
        final RectF box;
        final float fontSize;

        Slot(View view, RectF box, float fontSize) {
            this.view = view;
            this.box = box;
            this.fontSize = fontSize;
        }
    }
}
