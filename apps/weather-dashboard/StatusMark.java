package cn.local.sharpdashboard;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Path;
import android.view.View;

final class StatusMark extends View {
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Path contour = new Path();

    StatusMark(Context context) {
        super(context);
        setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
    }

    void setColor(int color) {
        if (paint.getColor() == color) return;
        paint.setColor(color);
        invalidate();
    }

    @Override protected void onDraw(Canvas canvas) {
        canvas.save();
        canvas.scale(getWidth() / 24f, getHeight() / 24f);
        canvas.drawRect(7f, 1f, 10f, 8f, paint);
        canvas.drawRect(14f, 1f, 17f, 8f, paint);
        contour.reset();
        contour.moveTo(4f, 7f);
        contour.lineTo(20f, 7f);
        contour.lineTo(20f, 11f);
        contour.cubicTo(20f, 16f, 16f, 19f, 12f, 19f);
        contour.cubicTo(8f, 19f, 4f, 16f, 4f, 11f);
        contour.close();
        canvas.drawPath(contour, paint);
        canvas.drawRect(10.5f, 17f, 13.5f, 24f, paint);
        canvas.restore();
    }
}
