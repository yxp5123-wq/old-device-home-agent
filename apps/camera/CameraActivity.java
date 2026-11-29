package cn.local.sharpcamera;

import android.app.Activity;
import android.content.Intent;
import android.graphics.Color;
import android.hardware.Camera;
import android.os.Bundle;
import android.view.Gravity;
import android.view.SurfaceHolder;
import android.view.SurfaceView;
import android.view.View;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.io.IOException;
import java.util.List;

public final class CameraActivity extends Activity implements SurfaceHolder.Callback {
    private Camera camera;
    private int back = -1;
    private int front = -1;
    private int selected = -1;
    private boolean resumed;
    private boolean capturing;
    private boolean writing;
    private FrameLayout viewport;
    private SurfaceView preview;
    private TextView status;
    private Button flip;
    private Button shutter;
    private Button photos;
    private PhotoStore store;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        store = PhotoStore.shared();
        Camera.CameraInfo info = new Camera.CameraInfo();
        for (int id = 0; id < Camera.getNumberOfCameras(); id++) {
            Camera.getCameraInfo(id, info);
            if (info.facing == Camera.CameraInfo.CAMERA_FACING_FRONT && front < 0) front = id;
            if (info.facing == Camera.CameraInfo.CAMERA_FACING_BACK && back < 0) back = id;
        }
        selected = back >= 0 ? back : front;

        LinearLayout layout = new LinearLayout(this);
        layout.setBackgroundColor(0xff121719);
        layout.setOrientation(LinearLayout.VERTICAL);
        viewport = new FrameLayout(this);
        viewport.setBackgroundColor(Color.BLACK);
        preview = new SurfaceView(this);
        viewport.addView(preview, new FrameLayout.LayoutParams(-1, -1, Gravity.CENTER));
        layout.addView(viewport, new LinearLayout.LayoutParams(-1, 0, 1));
        preview.getHolder().addCallback(this);
        preview.setContentDescription("相机取景");
        preview.setOnClickListener(new View.OnClickListener() {
            @Override public void onClick(View view) {
                if (camera == null) openCamera();
                else if (!capturing) {
                    try { camera.autoFocus(null); } catch (RuntimeException ignored) {}
                }
            }
        });

        status = new TextView(this);
        status.setTextColor(0xffd9e0e1);
        status.setGravity(Gravity.CENTER);
        status.setPadding(dp(8), dp(5), dp(8), dp(5));
        status.setVisibility(View.GONE);
        layout.addView(status, new LinearLayout.LayoutParams(-1, -2));

        LinearLayout controls = new LinearLayout(this);
        controls.setGravity(Gravity.CENTER_VERTICAL);
        controls.setPadding(dp(8), dp(4), dp(8), dp(7));
        flip = button(controls, "前摄", 1);
        shutter = button(controls, "拍照", 1.4f);
        shutter.setTextColor(0xff101716);
        shutter.setBackgroundColor(0xffb5ead8);
        photos = button(controls, "照片", 1);
        layout.addView(controls, new LinearLayout.LayoutParams(-1, -2));
        setContentView(layout);
        flip.setOnClickListener(new View.OnClickListener() {
            @Override public void onClick(View view) {
                if (front < 0 || back < 0 || capturing || writing) return;
                closeCamera();
                selected = selected == front ? back : front;
                openCamera();
            }
        });
        shutter.setOnClickListener(new View.OnClickListener() {
            @Override public void onClick(View view) { capture(); }
        });
        photos.setOnClickListener(new View.OnClickListener() {
            @Override public void onClick(View view) {
                startActivity(new Intent(CameraActivity.this, PhotosActivity.class));
            }
        });
        updateButtons();
    }

    private Button button(LinearLayout parent, String text, float weight) {
        Button button = new Button(this);
        button.setText(text);
        button.setMinHeight(dp(56));
        LinearLayout.LayoutParams dimensions = new LinearLayout.LayoutParams(0, dp(56), weight);
        dimensions.setMargins(dp(4), 0, dp(4), 0);
        parent.addView(button, dimensions);
        return button;
    }

    private int dp(int value) {
        return (int)(getResources().getDisplayMetrics().density * value + 0.5f);
    }

    private void message(String value) {
        status.setText(value);
        status.setVisibility(value.length() == 0 ? View.GONE : View.VISIBLE);
    }

    private void updateButtons() {
        boolean idle = !capturing && !writing;
        shutter.setEnabled(idle && camera != null);
        shutter.setAlpha(shutter.isEnabled() ? 1f : 0.45f);
        flip.setEnabled(idle && front >= 0 && back >= 0);
        flip.setText(selected == front ? "后摄" : "前摄");
        photos.setEnabled(idle);
    }

    @Override protected void onResume() {
        super.onResume();
        resumed = true;
        openCamera();
    }

    @Override protected void onPause() {
        resumed = false;
        closeCamera();
        super.onPause();
    }

    @Override public void surfaceCreated(SurfaceHolder holder) { openCamera(); }

    @Override public void surfaceChanged(SurfaceHolder holder, int format, int width, int height) {
        openCamera();
    }

    @Override public void surfaceDestroyed(SurfaceHolder holder) { closeCamera(); }

    private void openCamera() {
        if (!resumed || camera != null || !preview.getHolder().getSurface().isValid()) return;
        if (selected < 0) {
            message("系统未识别到摄像头");
            return;
        }
        try {
            camera = Camera.open(selected);
            Camera.CameraInfo info = new Camera.CameraInfo();
            Camera.getCameraInfo(selected, info);
            Camera.Parameters parameters = camera.getParameters();
            List<String> modes = parameters.getSupportedFocusModes();
            if (modes != null && modes.contains(Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE))
                parameters.setFocusMode(Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE);
            List<String> flash = parameters.getSupportedFlashModes();
            if (flash != null && flash.contains(Camera.Parameters.FLASH_MODE_OFF))
                parameters.setFlashMode(Camera.Parameters.FLASH_MODE_OFF);
            parameters.setRotation(info.orientation);
            parameters.setJpegQuality(88);
            List<Camera.Size> sizes = parameters.getSupportedPictureSizes();
            Camera.Size best = null;
            if (sizes != null) for (Camera.Size size : sizes) {
                int pixels = size.width * size.height;
                if (pixels <= 5200000 && (best == null || pixels > best.width * best.height))
                    best = size;
            }
            if (best != null) parameters.setPictureSize(best.width, best.height);
            camera.setParameters(parameters);
            int display = info.facing == Camera.CameraInfo.CAMERA_FACING_FRONT
                ? (360 - info.orientation) % 360 : info.orientation;
            camera.setDisplayOrientation(display);
            Camera.Size size = camera.getParameters().getPreviewSize();
            fitPreview(size.height, size.width);
            camera.setPreviewDisplay(preview.getHolder());
            camera.setErrorCallback(new Camera.ErrorCallback() {
                @Override public void onError(int code, Camera source) {
                    if (source == camera) {
                        closeCamera();
                        message("相机暂不可用，点取景区重试");
                    }
                }
            });
            camera.startPreview();
            message("");
        } catch (IOException e) {
            closeCamera();
            message("取景启动失败，点取景区重试");
        } catch (RuntimeException e) {
            closeCamera();
            message("相机暂不可用，点取景区重试");
        }
        updateButtons();
    }

    private void fitPreview(int imageWidth, int imageHeight) {
        int width = viewport.getWidth();
        int height = viewport.getHeight();
        if (width <= 0 || height <= 0 || imageWidth <= 0 || imageHeight <= 0) return;
        float scale = Math.min((float)width / imageWidth, (float)height / imageHeight);
        preview.setLayoutParams(new FrameLayout.LayoutParams(
            (int)(imageWidth * scale), (int)(imageHeight * scale), Gravity.CENTER));
    }

    private void closeCamera() {
        Camera previous = camera;
        camera = null;
        capturing = false;
        if (previous != null) {
            try { previous.release(); } catch (RuntimeException ignored) {}
        }
        updateButtons();
    }

    private void capture() {
        if (!resumed || camera == null || capturing || writing) return;
        capturing = true;
        updateButtons();
        try {
            camera.takePicture(null, null, new Camera.PictureCallback() {
                @Override public void onPictureTaken(final byte[] data, Camera source) {
                    capturing = false;
                    writing = true;
                    updateButtons();
                    new Thread(new Runnable() {
                        @Override public void run() {
                            String result;
                            try {
                                store.save(data);
                                result = "已保存，夏普可以识别";
                            } catch (IOException e) {
                                result = e.getMessage();
                            }
                            final String saved = result;
                            runOnUiThread(new Runnable() {
                                @Override public void run() {
                                    writing = false;
                                    if (resumed && camera != null) {
                                        try { camera.startPreview(); }
                                        catch (RuntimeException e) { closeCamera(); }
                                    }
                                    if (resumed) message(saved);
                                    updateButtons();
                                }
                            });
                        }
                    }, "save-photo").start();
                }
            });
        } catch (RuntimeException e) {
            closeCamera();
            message("拍照失败，点取景区重试");
        }
    }
}
