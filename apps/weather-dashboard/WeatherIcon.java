package cn.local.sharpdashboard;

import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.RectF;
import android.util.Log;
import android.view.View;

import java.io.IOException;
import java.io.InputStream;

final class WeatherIcon extends View {
    private static final String[] ICONS = {
        "sun", "partly-cloudy", "cloud", "fog", "rain", "snow", "thunder", "moon"
    };
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG | Paint.FILTER_BITMAP_FLAG);
    private final RectF bounds = new RectF();
    private int kind = -1;
    private Bitmap image;

    WeatherIcon(Context context) {
        super(context);
        setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
    }

    void setWeather(int code, boolean night) {
        int next = Weather.icon(code);
        if (next == 0 && night) next = 7;
        if (kind == next) return;
        kind = next;
        image = null;
        if (kind >= 0) {
            try {
                InputStream input = getContext().getAssets().open("weather/" + ICONS[kind] + ".png");
                try {
                    image = BitmapFactory.decodeStream(input);
                } finally {
                    input.close();
                }
            } catch (IOException error) {
                Log.w("SharpDashboard", "Could not load weather artwork", error);
            }
        }
        invalidate();
    }

    @Override protected void onDraw(Canvas canvas) {
        if (image == null) return;
        float size = Math.min(getWidth(), getHeight());
        float left = (getWidth() - size) / 2f;
        float top = (getHeight() - size) / 2f;
        bounds.set(left, top, left + size, top + size);
        canvas.drawBitmap(image, null, bounds, paint);
    }
}
