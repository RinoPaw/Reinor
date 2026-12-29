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
        if ("web".equals(getIntent().getStringExtra("mode"))) {
            // Local HTML only. The fixture has no Internet permission.
            android.webkit.WebView web = new android.webkit.WebView(this);
            web.getSettings().setJavaScriptEnabled(true);
            setContentView(web);
            web.loadDataWithBaseURL(null,
                "<meta name='viewport' content='width=device-width'>" +
                "<main style='padding-top:25vh'><h1 id='heading'>First page</h1>" +
                "<nav><button id='page' aria-current='page'>Page 1</button></nav>" +
                "<button onclick=\"this.textContent='Selected'\">Choose</button>" +
                "<button onclick=\"this.style.background='green';setTimeout(function(){" +
                "document.getElementById('heading').textContent='Second page';" +
                "document.getElementById('page').textContent='Page 2'},800)\">Advance</button></main>",
                "text/html","UTF-8",null);
            return;
        }
        LinearLayout panel = new LinearLayout(this);
        panel.setOrientation(LinearLayout.VERTICAL);
        // Edge-to-edge activities can lose the first row to system overlays.
        // Keep every fixture target away from both screen edges.
        panel.setGravity(android.view.Gravity.CENTER_VERTICAL);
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
        tick.setOnClickListener(new android.view.View.OnClickListener() {
            public void onClick(android.view.View v) { clock.setText("01:24"); }
        });
        panel.addView(clock);
        panel.addView(tick);

        final TextView page = new TextView(this);
        page.setText("Old title");
        final Button next = new Button(this);
        next.setAllCaps(false);
        next.setText("Advance");
        next.setOnClickListener(new android.view.View.OnClickListener() {
            private int clicks;
            public void onClick(android.view.View v) {
                if (++clicks>1) clock.setText("Duplicate");
                next.setSelected(true);
                page.postDelayed(new Runnable() {
                    public void run() { page.setText("New title"); }
                },800);
            }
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
