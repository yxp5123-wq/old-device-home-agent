package cn.local.sharpremote;

import android.app.Activity;
import android.content.res.ColorStateList;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.StateListDrawable;
import android.net.LocalSocket;
import android.net.LocalSocketAddress;
import android.os.Bundle;
import android.util.Log;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.io.IOException;
import java.util.ArrayList;
import java.util.Locale;

public final class RemoteActivity extends Activity {
    private static final String SOCKET = "zsk.sharp.remote.v1";
    private static final int BACKGROUND = 0xff121820;
    private static final int CARD = 0xff222e3c;
    private static final int WHITE = 0xfff4f7fb;
    private static final int MUTED = 0xffb5c4d4;
    private static final int ACCENT = 0xffb3e8d3;
    private static final int POWER = 0xffffc5b7;
    private static final int PING = 0xff;

    private final ArrayList<Button> remoteButtons = new ArrayList<Button>();
    private TextView status;
    private LinearLayout more;
    private boolean busy;

    @Override public void onCreate(Bundle saved) {
        super.onCreate(saved);
        LinearLayout page = column();
        page.setBackgroundColor(BACKGROUND);

        LinearLayout header = column();
        header.setPadding(dp(16), dp(12), dp(16), dp(8));
        TextView title = text("红外遥控器", 25, WHITE);
        title.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
        header.addView(title);
        header.addView(text("康佳 LED70U5", 13, MUTED));
        page.addView(header);

        ScrollView scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        LinearLayout keys = column();
        keys.setPadding(dp(12), 0, dp(12), dp(12));
        scroll.addView(keys);
        page.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));

        LinearLayout row = row(keys);
        key(row, "电源", 0x0b, POWER, 50);
        key(row, "静音", 0x14, CARD, 50);
        row = row(keys);
        key(row, "返回", 0x30, CARD, 49);
        key(row, "↑ 上", 0x2b, CARD, 49);
        key(row, "主页", 0x38, CARD, 49);
        row = row(keys);
        key(row, "← 左", 0x2d, CARD, 49);
        key(row, "确认", 0x2f, ACCENT, 49);
        key(row, "右 →", 0x2e, CARD, 49);
        row = row(keys);
        key(row, "菜单", 0x15, CARD, 49);
        key(row, "↓ 下", 0x2c, CARD, 49);
        key(row, "信号源", 0x1c, CARD, 49);
        row = row(keys);
        key(row, "音量＋", 0x13, ACCENT, 52);
        key(row, "频道＋", 0x11, CARD, 52);
        row = row(keys);
        key(row, "音量－", 0x12, ACCENT, 52);
        key(row, "频道－", 0x10, CARD, 52);

        for (int first = 1; first <= 7; first += 3) {
            row = row(keys);
            for (int number = first; number < first + 3; number++) {
                key(row, Integer.toString(number), number, CARD, 45);
            }
        }
        row = row(keys);
        key(row, "图像", 0x1d, CARD, 45);
        key(row, "0", 0, CARD, 45);
        final Button toggle = button(row, "更多功能", CARD, 45);
        more = column();
        more.setVisibility(View.GONE);
        keys.addView(more);
        row = row(more);
        key(row, "显示信息", 0x0a, CARD, 47);
        key(row, "声音模式", 0x0d, CARD, 47);
        row = row(more);
        key(row, "节目列表", 0x2a, CARD, 47);
        key(row, "节目收藏", 0x25, CARD, 47);
        row = row(more);
        key(row, "上一页", 0x27, CARD, 47);
        key(row, "下一页", 0x24, CARD, 47);
        row = row(more);
        key(row, "画面比例", 0x1e, CARD, 47);
        key(row, "HDMI", 0x31, CARD, 47);
        toggle.setOnClickListener(new View.OnClickListener() {
            @Override public void onClick(View view) {
                boolean open = more.getVisibility() != View.VISIBLE;
                more.setVisibility(open ? View.VISIBLE : View.GONE);
                toggle.setText(open ? "收起功能" : "更多功能");
            }
        });

        status = text("对准电视后点按", 14, WHITE);
        status.setGravity(Gravity.CENTER_VERTICAL);
        status.setMinHeight(dp(44));
        status.setPadding(dp(16), dp(6), dp(16), dp(6));
        status.setBackgroundColor(0xff1b2632);
        page.addView(status, new LinearLayout.LayoutParams(-1, -2));
        setContentView(page);
        request(PING, "");
    }

    private LinearLayout column() {
        LinearLayout view = new LinearLayout(this);
        view.setOrientation(LinearLayout.VERTICAL);
        return view;
    }

    private LinearLayout row(LinearLayout parent) {
        LinearLayout view = new LinearLayout(this);
        view.setOrientation(LinearLayout.HORIZONTAL);
        parent.addView(view, new LinearLayout.LayoutParams(-1, -2));
        return view;
    }

    private TextView text(String label, int size, int color) {
        TextView view = new TextView(this);
        view.setText(label);
        view.setTextSize(size);
        view.setTextColor(color);
        return view;
    }

    private int dp(int size) {
        return Math.round(getResources().getDisplayMetrics().density * size);
    }

    private GradientDrawable fill(int color) {
        GradientDrawable shape = new GradientDrawable();
        shape.setColor(color);
        shape.setCornerRadius(dp(10));
        return shape;
    }

    private Button button(LinearLayout row, String title, int color, int height) {
        Button button = new Button(this);
        button.setText(title);
        button.setTextSize(16);
        button.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
        button.setPadding(dp(4), 0, dp(4), 0);
        StateListDrawable shapes = new StateListDrawable();
        shapes.addState(new int[] {-android.R.attr.state_enabled}, fill(0xff202a35));
        shapes.addState(new int[] {android.R.attr.state_pressed}, fill(0xff58778b));
        shapes.addState(new int[] {}, fill(color));
        button.setBackground(shapes);
        button.setTextColor(new ColorStateList(
            new int[][] {{-android.R.attr.state_enabled}, {}},
            new int[] {MUTED, color == CARD ? WHITE : BACKGROUND}));
        LinearLayout.LayoutParams size = new LinearLayout.LayoutParams(0, dp(height), 1);
        size.setMargins(dp(4), dp(4), dp(4), dp(4));
        row.addView(button, size);
        return button;
    }

    private void key(LinearLayout row, final String label, final int code, int color, int height) {
        Button button = button(row, label, color, height);
        remoteButtons.add(button);
        button.setOnClickListener(new View.OnClickListener() {
            @Override public void onClick(View view) { request(code, label); }
        });
    }

    private void setBusy(boolean value) {
        busy = value;
        for (Button button : remoteButtons) button.setEnabled(!value);
    }

    private void request(final int code, final String label) {
        if (busy) return;
        setBusy(true);
        if (code != PING) status.setText("正在发送 " + label);
        new Thread(new Runnable() {
            @Override public void run() {
                final String message = exchange(code, label);
                runOnUiThread(new Runnable() {
                    @Override public void run() {
                        if (isFinishing()) return;
                        status.setText(message);
                        setBusy(false);
                    }
                });
            }
        }, "SharpRemote").start();
    }

    private String exchange(int code, String label) {
        LocalSocket connection = new LocalSocket();
        try {
            connection.connect(new LocalSocketAddress(SOCKET, LocalSocketAddress.Namespace.ABSTRACT));
            if (connection.getPeerCredentials().getUid() != 0) return "红外服务身份异常";
            connection.setSoTimeout(1800);
            connection.getOutputStream().write(code);
            int reply = connection.getInputStream().read();
            if (reply == 1) {
                if (code == PING) return "对准电视后点按";
                return String.format(Locale.US, "已发送 %s  ·  0x02%02X", label, code);
            }
            if (reply == 2) {
                return String.format(Locale.US, "测试通过 %s  ·  0x02%02X", label, code);
            }
            return "发送失败，请重试";
        } catch (IOException error) {
            Log.w("SharpRemote", "IR connection", error);
            return "红外服务暂不可用";
        } finally {
            try { connection.close(); } catch (IOException ignored) {}
        }
    }
}
