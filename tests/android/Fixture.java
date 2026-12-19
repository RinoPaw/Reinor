package dev.reinor.fixture;

import android.app.Activity;
import android.os.Bundle;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

public final class Fixture extends Activity {
    public void onCreate(Bundle state) {
        super.onCreate(state);
        LinearLayout panel = new LinearLayout(this);
        panel.setOrientation(LinearLayout.VERTICAL);
        Button button = new Button(this);
        button.setAllCaps(false);
        button.setText("Next");
        final TextView count = new TextView(this);
        count.setText("Zero");
        button.setOnClickListener(new android.view.View.OnClickListener() {
            public void onClick(android.view.View v) {
                count.setText("Zero".equals(count.getText().toString()) ? "One" : "Two");
            }
        });
        panel.addView(button);
        panel.addView(count);
        setContentView(panel);
    }
}
