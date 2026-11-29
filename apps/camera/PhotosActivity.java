package cn.local.sharpcamera;

import android.app.Activity;
import android.app.AlertDialog;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Matrix;
import android.media.ExifInterface;
import android.os.Bundle;
import android.view.Gravity;
import android.view.View;
import android.widget.AdapterView;
import android.widget.ArrayAdapter;
import android.widget.ImageView;
import android.widget.ListView;
import android.widget.TextView;
import java.io.File;
import java.io.IOException;

public final class PhotosActivity extends Activity {
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        final File[] photos = PhotoStore.shared().list();
        if (photos.length == 0) {
            TextView empty = new TextView(this);
            empty.setText("还没有照片");
            empty.setGravity(Gravity.CENTER);
            setContentView(empty);
            return;
        }
        String[] names = new String[photos.length];
        for (int i = 0; i < photos.length; i++) names[i] = photos[i].getName();
        ListView list = new ListView(this);
        list.setAdapter(new ArrayAdapter<String>(this, android.R.layout.simple_list_item_1, names));
        list.setOnItemClickListener(new AdapterView.OnItemClickListener() {
            @Override public void onItemClick(AdapterView<?> parent, View view, int index, long id) {
                show(photos[index]);
            }
        });
        setContentView(list);
    }

    private void show(File file) {
        BitmapFactory.Options options = new BitmapFactory.Options();
        options.inJustDecodeBounds = true;
        BitmapFactory.decodeFile(file.getAbsolutePath(), options);
        int sample = 1;
        while (options.outWidth / sample > 1280 || options.outHeight / sample > 1280) sample *= 2;
        options.inSampleSize = sample;
        options.inJustDecodeBounds = false;
        Bitmap bitmap = BitmapFactory.decodeFile(file.getAbsolutePath(), options);
        if (bitmap == null) {
            new AlertDialog.Builder(this).setMessage("照片无法读取")
                .setPositiveButton("关闭", null).show();
            return;
        }
        int angle = rotation(file);
        if (angle != 0) {
            Matrix transform = new Matrix();
            transform.postRotate(angle);
            Bitmap upright = Bitmap.createBitmap(bitmap, 0, 0, bitmap.getWidth(),
                bitmap.getHeight(), transform, true);
            if (upright != bitmap) bitmap.recycle();
            bitmap = upright;
        }
        ImageView image = new ImageView(this);
        image.setScaleType(ImageView.ScaleType.FIT_CENTER);
        image.setAdjustViewBounds(true);
        image.setMaxHeight((int)(getResources().getDisplayMetrics().heightPixels * 0.70));
        image.setImageBitmap(bitmap);
        new AlertDialog.Builder(this).setTitle(file.getName()).setView(image)
            .setPositiveButton("关闭", null).show();
    }

    private int rotation(File file) {
        try {
            int value = new ExifInterface(file.getAbsolutePath()).getAttributeInt(
                ExifInterface.TAG_ORIENTATION, ExifInterface.ORIENTATION_NORMAL);
            if (value == ExifInterface.ORIENTATION_ROTATE_90) return 90;
            if (value == ExifInterface.ORIENTATION_ROTATE_180) return 180;
            if (value == ExifInterface.ORIENTATION_ROTATE_270) return 270;
        } catch (IOException ignored) {}
        return 0;
    }
}
