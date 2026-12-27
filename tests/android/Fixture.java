package dev.reinor.fixture;

import android.app.Activity;
import android.os.Bundle;
import android.widget.Button;
import android.widget.EditText;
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
        final TextView clock = new TextView(this);
        clock.setText("01:25");
        Button tick = new Button(this);
        tick.setAllCaps(false);
        tick.setText("Tick");
        tick.setOnClickListener(v -> clock.setText("01:24"));
        panel.addView(clock);
        panel.addView(tick);

        final TextView page = new TextView(this);
        page.setText("Old title");
        final Button next = new Button(this);
        next.setAllCaps(false);
        next.setText("Advance");
        next.setOnClickListener(v -> {
            next.setSelected(true);
            page.postDelayed(() -> page.setText("New title"),800);
        });
        panel.addView(page);
        panel.addView(next);
        TextView blank = new TextView(this);
        blank.setText("\n");
        panel.addView(blank);
        EditText editor = new EditText(this);
        editor.setText("\n");
        editor.setShowSoftInputOnFocus(false);
        editor.setMaxLines(3);
        panel.addView(editor);
        setContentView(panel);
        editor.requestFocus();
    }
}
