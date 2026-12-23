package dev.reinor;

import android.accessibilityservice.AccessibilityServiceInfo;
import android.app.UiAutomation;
import android.graphics.Bitmap;
import android.graphics.Rect;
import android.os.Bundle;
import android.os.HandlerThread;
import android.os.Looper;
import android.os.SystemClock;
import android.view.InputDevice;
import android.view.InputEvent;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;
import java.io.*;
import java.util.*;
import org.json.*;

// Runs under an owner-authorized shell identity. Only the parent has the pipes.
// No network, filesystem RPC, arbitrary shell commands or long-lived credentials.
public final class Bridge {
    private static UiAutomation ui;
    private static final Object events = new Object();
    private static long generation;
    private static final int MAX_NODES = 450;
    private static final class Failure extends Exception {
        Failure(String code) { super(code); }
    }
    private static void check(boolean ok, String code) throws Failure {
        if (!ok) throw new Failure(code);
    }
    private static void connect() throws Exception {
        check(android.os.Process.myUid() == 2000, "SHELL_UID_REQUIRED");
        HandlerThread thread = new HandlerThread("ReinorEvents");
        thread.start();
        Class<?> binder = Class.forName("android.app.IUiAutomationConnection");
        Object client = Class.forName("android.app.UiAutomationConnection").getConstructor().newInstance();
        ui = UiAutomation.class.getConstructor(Looper.class, binder).newInstance(thread.getLooper(), client);
        UiAutomation.class.getMethod("connect", int.class).invoke(ui, UiAutomation.FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES);
        AccessibilityServiceInfo info = ui.getServiceInfo();
        info.flags |= AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS | AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS;
        ui.setServiceInfo(info);
        ui.setOnAccessibilityEventListener(new UiAutomation.OnAccessibilityEventListener() { public void onAccessibilityEvent(android.view.accessibility.AccessibilityEvent event) {
            synchronized (events) { generation++; events.notifyAll(); } }
        });
    }
    private static String str(CharSequence s) {
        return s == null ? "" : s.subSequence(0, Math.min(256,s.length())).toString();
    }
    private static AccessibilityNodeInfo root(String pkg) throws Exception {
        AccessibilityNodeInfo n = ui.getRootInActiveWindow();
        check(n != null, "NO_ACTIVE_WINDOW");
        check(pkg.isEmpty() || pkg.equals(str(n.getPackageName())), "FOREGROUND_CHANGED");
        return n;
    }
    private static void putString(JSONObject obj, String k, String v) throws JSONException {
        if (!v.isEmpty()) obj.put(k,v);
    }
    private static final class Tree {
        final JSONArray nodes = new JSONArray();
        final List<AccessibilityNodeInfo> matches = new ArrayList<>();
        boolean truncated;
        Tree(AccessibilityNodeInfo root, String text, String id, boolean describe) throws Exception {
            ArrayDeque<AccessibilityNodeInfo> q = new ArrayDeque<>();
            q.add(root);
            int seen = 0;
            while (!q.isEmpty()) {
                AccessibilityNodeInfo n = q.removeFirst();
                seen++;
                if (n.isVisibleToUser()) {
                    boolean secret = n.isPassword();
                    String label = secret ? "" : str(n.getText());
                    String desc = secret ? "" : str(n.getContentDescription());
                    String resource = str(n.getViewIdResourceName());
                    if (!secret && (!text.isEmpty() || !id.isEmpty()) && (text.isEmpty() ||
                         text.equals(label) || text.equals(desc)) && (id.isEmpty() || id.equals(resource))) matches.add(n);
                    if (describe) {
                        Rect b = new Rect();
                        n.getBoundsInScreen(b);
                        JSONObject o = new JSONObject().put("bounds",new JSONArray(new int[]{b.left,b.top,b.right,b.bottom}));
                        putString(o,"class",str(n.getClassName()));
                        putString(o,"text",label);
                        putString(o,"description",desc);
                        putString(o,"id",resource);
                        if (secret) o.put("password",true);
                        if (n.isClickable()) o.put("clickable",true);
                        if (n.isEditable()) o.put("editable",true);
                        if (n.isChecked()) o.put("checked",true);
                        if (n.isSelected()) o.put("selected",true);
                        if (n.isFocused()) o.put("focused",true);
                        if (!n.isEnabled()) o.put("disabled",true);
                        nodes.put(o);
                    }
                }
                for (int i=0; i<n.getChildCount(); i++) {
                    if (seen + q.size() >= MAX_NODES) { truncated=true; break; }
                    AccessibilityNodeInfo child = n.getChild(i);
                    if (child != null) q.add(child);
                }
            }
        }
    }
    private static void guard(AccessibilityNodeInfo active, String pkg) throws Exception {
        AccessibilityNodeInfo current = root(pkg);
        check(current.getWindowId()==active.getWindowId() && current.isVisibleToUser(), "WINDOW_CHANGED");
    }
    private static void touchable(List<AccessibilityWindowInfo> windows,int window, int x, int y) throws Exception {
        Rect bounds = new Rect();
        for (AccessibilityWindowInfo w : windows) {
            w.getBoundsInScreen(bounds);
            if (bounds.contains(x,y)) {
                check(w.getId()==window, "POINT_OCCLUDED");
                return;
            }
        }
        throw new Failure("OUTSIDE_ACTIVE_WINDOW");
    }
    private static boolean inject(InputEvent event) throws Failure {
        try { return ui.injectInputEvent(event, true); }
        catch (SecurityException denied) { throw new Failure("INJECTION_DENIED"); }
    }
    private static boolean act(AccessibilityNodeInfo node, int action, Bundle args) throws Failure {
        try { return node.performAction(action, args); }
        catch (SecurityException denied) { throw new Failure("NODE_ACTION_DENIED"); }
    }
    private static void motion(long start, int action, float x, float y) throws Exception {
        MotionEvent ev = MotionEvent.obtain(start,SystemClock.uptimeMillis(),action,x,y,0);
        try {
            ev.setSource(InputDevice.SOURCE_TOUCHSCREEN);
            check(inject(ev), "INJECTION_REJECTED");
        } finally { ev.recycle(); }
    }
    private static void gesture(JSONObject a, int win, boolean swipe) throws Exception {
        int x = a.getInt("x"), y = a.getInt("y");
        int x2 = swipe ? a.getInt("to_x") : x, y2 = swipe ? a.getInt("to_y") : y;
        int ms = swipe ? a.optInt("duration_ms",300) : 0;
        int count = Math.max(1,ms/20);
        List<AccessibilityWindowInfo> windows=ui.getWindows();
        for (int i=0;i<=count;i++) touchable(windows,win,x+(x2-x)*i/count,y+(y2-y)*i/count);
        long start = SystemClock.uptimeMillis();
        motion(start, MotionEvent.ACTION_DOWN,x,y);
        try {
            for (int i=1; i<count; i++) {
                SystemClock.sleep(Math.max(0,start+ms*i/count-SystemClock.uptimeMillis()));
                motion(start,MotionEvent.ACTION_MOVE,x+(x2-x)*i/count,y+(y2-y)*i/count);
            }
            SystemClock.sleep(Math.max(0,start+ms-SystemClock.uptimeMillis()));
            motion(start,MotionEvent.ACTION_UP,x2,y2);
        } catch (Exception e) {
            motion(start, MotionEvent.ACTION_CANCEL,x,y);
            throw e;
        }
    }
    // Fingerprint only the redacted data exposed to the caller. Include window
    // identity even when two apps render an otherwise identical tree.
    private static String state(String pkg, int win, Tree tree) throws Exception {
        byte[] data = new JSONArray().put(pkg).put(win).put(tree.truncated).put(tree.nodes)
            .toString().getBytes("UTF-8");
        byte[] digest = java.security.MessageDigest.getInstance("SHA-256").digest(data);
        StringBuilder key = new StringBuilder(64);
        for (byte b : digest) {
            key.append(Character.forDigit((b & 255) >>> 4,16));
            key.append(Character.forDigit(b & 15,16));
        }
        return key.toString();
    }

    private static void describe(JSONObject out, Tree tree, String key) throws Exception {
        out.put("state",key).put("truncated",tree.truncated).put("nodes",tree.nodes);
    }

    // Re-read after accessibility events. A bounded fallback covers missing
    // events. No image or node cache survives a request.
    private static void feedback(JSONObject a, JSONObject out, String pkg, int window,
                                 String previous, boolean action) throws Exception {
        boolean condition = a.has("wait_text") || a.has("wait_id");
        long end = SystemClock.uptimeMillis() + a.optInt("wait_ms", action || condition ? 2000 : 0);
        String candidate = null;
        long first = 0;
        for (;;) {
            long rev;
            synchronized (events) { rev = generation; }
            AccessibilityNodeInfo active = root(pkg);
            int win = active.getWindowId();
            check(!action || win == window, "WINDOW_CHANGED");
            Tree tree = new Tree(active,a.optString("wait_text"),a.optString("wait_id"),true);
            guard(active,pkg);
            String key = state(pkg,win,tree);
            long now = SystemClock.uptimeMillis();
            out.put("window_id",win).put("state",key).put("truncated",tree.truncated);
            if (!action) {
                if (!key.equals(previous) && (!condition || !tree.matches.isEmpty())) {
                    if (condition) out.put("matched",true);
                    describe(out,tree,key);
                    return;
                }
                if (now >= end) {
                    check(!condition,"WAIT_TIMEOUT");
                    out.put("unchanged",true);
                    return;
                }
            } else {
                check(!tree.truncated,"INCOMPLETE_TREE");
                // Require the same changed result twice, separated by a short
                // settling interval, before allowing a dependent action.
                if (!key.equals(previous) && (!condition || !tree.matches.isEmpty())) {
                    if (!key.equals(candidate)) { candidate = key; first = now; }
                    else if (now-first >= 80) {
                        describe(out,tree,key);
                        out.put("matched",true);
                        return;
                    }
                } else candidate = null;
                if (now >= end) {
                    describe(out,tree,key);
                    out.put("error","WAIT_TIMEOUT");
                    return;
                }
            }
            long delay = candidate == null ? 250 : Math.max(1,80-(now-first));
            synchronized (events) {
                if (generation == rev) events.wait(Math.max(1,Math.min(delay,end-now)));
            }
        }
    }

    private static byte[] handle(JSONObject a, JSONObject out) throws Exception {
        String op=a.getString("op"), pkg=a.optString("package");
        if (op.equals("probe")) {
            out.put("uid",android.os.Process.myUid()).put("sdk",android.os.Build.VERSION.SDK_INT);
            return null;
        }
        AccessibilityNodeInfo r=root(pkg);
        String foreground=str(r.getPackageName());
        int win=r.getWindowId();
        out.put("package",foreground).put("window_id",win);
        if (op.equals("observe") || op.equals("capture")) {
            if (op.equals("observe")) {
                if (a.has("window_id")) check(win==a.getInt("window_id"),"WINDOW_CHANGED");
                feedback(a,out,foreground,win,a.optString("since"),false);
                r = root(foreground);
                check(r.getWindowId()==out.getInt("window_id"),"WINDOW_CHANGED");
                if (a.has("window_id")) check(r.getWindowId()==win,"WINDOW_CHANGED");
            }
            byte[] bytes=null;
            if (op.equals("capture") || a.optBoolean("screenshot")) {
                Bitmap b;
                try { b=ui.takeScreenshot(); }
                catch (SecurityException denied) { throw new Failure("CAPTURE_DENIED"); }
                check(b!=null,"CAPTURE_UNAVAILABLE");
                try {
                    int w=b.getWidth(),h=b.getHeight(), limit=a.optInt("max_width",720);
                    out.put("physical_width",w).put("physical_height",h);
                    if (w>limit) {
                        Bitmap small=Bitmap.createScaledBitmap(b,limit,Math.max(1,h*limit/w),true);
                        b.recycle(); b=small;
                    }
                    out.put("width",b.getWidth()).put("height",b.getHeight());
                    ByteArrayOutputStream os=new ByteArrayOutputStream();
                    check(b.compress(Bitmap.CompressFormat.JPEG,a.optInt("quality",75),os),"JPEG_FAILED");
                    check(os.size()<=2500000,"REDUCE_IMAGE_SIZE");
                    bytes=os.toByteArray();
                } finally { b.recycle(); }
            }
            guard(r,foreground);
            return bytes;
        }
        check(!pkg.isEmpty(),"PACKAGE_REQUIRED");
        check(a.getInt("window_id")==win,"WINDOW_CHANGED");
        String text=a.optString("text"), id=a.optString("resource_id");
        Tree tree=new Tree(r,text,id,true);
        check(!tree.truncated, "INCOMPLETE_TREE");
        check(state(pkg,win,tree).equals(a.getString("expected_state")), "STALE_STATE");
        if (op.equals("input") || (op.equals("tap") && !a.has("x"))) {
            check(tree.matches.size()==1,tree.matches.isEmpty()?"TARGET_NOT_FOUND":"AMBIGUOUS_TARGET");
            AccessibilityNodeInfo n=tree.matches.get(0);
            guard(r,pkg);
            check(n.refresh() && n.isVisibleToUser() && n.isEnabled() && !n.isPassword() &&
                pkg.equals(str(n.getPackageName())) && n.getWindowId()==win &&
                (text.isEmpty() || text.equals(str(n.getText())) || text.equals(str(n.getContentDescription()))) &&
                (id.isEmpty() || id.equals(str(n.getViewIdResourceName()))),"TARGET_CHANGED");
            if (op.equals("input")) {
                Bundle b=new Bundle();
                b.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE,a.getString("value"));
                check(n.isEditable() && act(n,AccessibilityNodeInfo.ACTION_SET_TEXT,b),"SET_TEXT_REJECTED");
            } else {
                check(n.isClickable() && act(n,AccessibilityNodeInfo.ACTION_CLICK,null),"CLICK_REJECTED");
            }
        } else {
            guard(r,pkg);
            if (op.equals("key")) {
                String key=a.getString("key");
                int code=key.equals("BACK")?KeyEvent.KEYCODE_BACK:key.equals("HOME")?KeyEvent.KEYCODE_HOME:KeyEvent.KEYCODE_ENTER;
                check(inject(new KeyEvent(KeyEvent.ACTION_DOWN,code)) &&
                    inject(new KeyEvent(KeyEvent.ACTION_UP,code)),"KEY_REJECTED");
            } else gesture(a,win,op.equals("swipe"));
        }
        out.put("action_accepted",true);
        feedback(a,out,pkg,win,a.getString("expected_state"),true);
        return null;
    }
    public static void main(String[] args) {
        Looper.prepareMainLooper();
        new Thread(new Runnable() { public void run() { serve(); } }, "ReinorRequests").start();
        Looper.loop();
    }
    private static void serve() {
        try {
            connect();
            DataInputStream in=new DataInputStream(new BufferedInputStream(new FileInputStream(FileDescriptor.in)));
            DataOutputStream pipe=new DataOutputStream(new BufferedOutputStream(new FileOutputStream(FileDescriptor.out)));
            while (true) {
                int len=in.readInt();
                if (len<1 || len>32768) break;
                byte[] buf=new byte[len]; in.readFully(buf);
                long start=SystemClock.elapsedRealtime();
                JSONObject out=new JSONObject(); byte[] image=null;
                try { image=handle(new JSONObject(new String(buf,"UTF-8")),out); }
                catch (Failure e) {out.remove("nodes");out.put("error",e.getMessage());}
                catch (SecurityException e) {out.remove("nodes");out.put("error","WINDOW_ACCESS_DENIED");}
                catch (Exception e) {out.remove("nodes");out.put("error",e.getClass().getSimpleName());}
                out.put("elapsed_ms",SystemClock.elapsedRealtime()-start);
                byte[] meta=out.toString().getBytes("UTF-8");
                if (meta.length>1048576) {
                    out.remove("nodes");
                    out.put("error","TREE_TOO_LARGE");
                    meta=out.toString().getBytes("UTF-8");
                    image=null;
                }
                pipe.writeInt(meta.length);pipe.write(meta);
                pipe.writeInt(image==null?0:image.length);
                if (image!=null) pipe.write(image);
                pipe.flush();
            }
        } catch (EOFException ignored) {
        } catch (Throwable e) {
            System.err.println("Bridge: "+e.getClass().getSimpleName());
            if (e.getCause()!=null) System.err.println("Cause: "+e.getCause().getClass().getSimpleName());
        } finally {
            if (ui!=null) try {UiAutomation.class.getMethod("disconnect").invoke(ui);} catch(Throwable ignored){}
            System.exit(0);
        }
    }
}
