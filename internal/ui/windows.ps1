$ErrorActionPreference='Stop'
[Console]::InputEncoding=[Text.Encoding]::UTF8
[Console]::OutputEncoding=New-Object Text.UTF8Encoding($false)
$q=ConvertFrom-Json -InputObject ([Console]::In.ReadToEnd())
$accepted=$false
function Emit($data){[Console]::WriteLine((ConvertTo-Json -Compress -Depth 8 -InputObject $data));exit 0}
function Fail($why){Emit @{error=$why;action_accepted=$script:accepted}}
function HashText($text){
 $sha=[Security.Cryptography.SHA256]::Create()
 try{return ([BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($text)))).Replace('-','').ToLowerInvariant()}
 finally{$sha.Dispose()}
}
try{
Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes,System.Drawing,System.Windows.Forms
Add-Type -ReferencedAssemblies System.Drawing,System.Windows.Forms -TypeDefinition @'
using System;
using System.Drawing;
using System.Windows.Forms;
using System.Runtime.InteropServices;
using System.Collections.Generic;
public class Native {
 [StructLayout(LayoutKind.Sequential)] public struct Rect {public int L,T,R,B;}
 [StructLayout(LayoutKind.Sequential)] public struct Pt {public int X,Y;}
 public delegate bool EnumFn(IntPtr h,IntPtr x);
 [DllImport("user32.dll")] static extern bool EnumWindows(EnumFn f, IntPtr arg);
 [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
 [DllImport("user32.dll")] public static extern bool IsIconic(IntPtr h);
 [DllImport("user32.dll",CharSet=CharSet.Unicode)] static extern int GetWindowText(IntPtr h,System.Text.StringBuilder b,int n);
 [DllImport("user32.dll")] static extern int GetWindowThreadProcessId(IntPtr h,out int pid);
 [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
 [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
 [DllImport("user32.dll")] public static extern bool ShowWindowAsync(IntPtr h,int cmd);
 [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h,out Rect b);
 [DllImport("user32.dll")] public static extern bool PrintWindow(IntPtr h,IntPtr dc,int flags);
 [DllImport("user32.dll")] static extern IntPtr SetThreadDpiAwarenessContext(IntPtr ctx);
 [DllImport("user32.dll")] static extern bool SetProcessDPIAware();
 [DllImport("user32.dll")] static extern bool IsProcessDPIAware();
 [DllImport("user32.dll")] static extern int GetDpiForWindow(IntPtr h);
 [DllImport("user32.dll")] static extern IntPtr WindowFromPoint(Pt pt);
 [DllImport("user32.dll")] static extern IntPtr GetAncestor(IntPtr h,int flags);
 [DllImport("user32.dll")] static extern bool ScreenToClient(IntPtr h,ref Pt pt);
 [DllImport("user32.dll")] static extern bool PostMessage(IntPtr h,int msg,IntPtr wp,IntPtr lp);
 [DllImport("user32.dll")] static extern short GetAsyncKeyState(int vk);
 [DllImport("user32.dll")] static extern IntPtr OpenInputDesktop(int flags,bool inherit,int access);
 [DllImport("user32.dll")] static extern bool CloseDesktop(IntPtr h);
 public static bool Ready(){
  IntPtr d=OpenInputDesktop(0,false,1);
  if(d==IntPtr.Zero)return false;
  CloseDesktop(d);return GetAsyncKeyState(27)>=0;
 }
 public static string DPI(){
  try {return SetThreadDpiAwarenessContext(new IntPtr(-4))!=IntPtr.Zero?"PMv2":"unknown";}
  catch(EntryPointNotFoundException){return IsProcessDPIAware()||SetProcessDPIAware()?"system":"unknown";}
 }
 public static int Scale(IntPtr h){try{return GetDpiForWindow(h);}catch(EntryPointNotFoundException){return 0;}}
 public static int Owner(IntPtr h){int id;GetWindowThreadProcessId(h,out id);return id;}
 public static string Title(IntPtr h){var b=new System.Text.StringBuilder(257);GetWindowText(h,b,257);return b.ToString();}
 public static IntPtr[] List(){
  var a=new List<IntPtr>();EnumWindows(delegate(IntPtr h,IntPtr x){if(IsWindowVisible(h)&&Title(h).Length>0)a.Add(h);return a.Count<128;},IntPtr.Zero);return a.ToArray();
 }
 static IntPtr Pack(Pt p){return new IntPtr((p.X&65535)|((p.Y&65535)<<16));}
 public static bool Button(IntPtr parent,int pid,IntPtr button){
  return Ready() && GetForegroundWindow()==parent && GetAncestor(button,2)==parent && Owner(button)==pid && PostMessage(button,245,IntPtr.Zero,IntPtr.Zero);
 }
 public static bool PointAction(IntPtr h,int pid,int x,int y,string op,int lines){
  Pt pt=new Pt{X=x,Y=y};IntPtr target=WindowFromPoint(pt);
  if(!Ready()||GetForegroundWindow()!=h||GetAncestor(target,2)!=h||Owner(target)!=pid)return false;
  if(op=="scroll")return PostMessage(target,522,new IntPtr((lines*120)<<16),Pack(pt));
  if(!ScreenToClient(target,ref pt)||pt.X<0||pt.Y<0||pt.X>32767||pt.Y>32767)return false;
  var lp=Pack(pt);bool right=op=="right_click";
  if(!PostMessage(target,right?516:513,new IntPtr(right?2:1),lp)||!PostMessage(target,right?517:514,IntPtr.Zero,lp))return false;
  return op!="double_click"||(PostMessage(target,515,new IntPtr(1),lp)&&PostMessage(target,514,IntPtr.Zero,lp));
 }
}

// Post-dispatch feedback only. This window has no controls, captures no
// input and never moves the system cursor. Dispose before the next snapshot.
public sealed class ClickMarker : Form {
 const int Transparent=0x20, ToolWindow=0x80, Layered=0x80000, NoActivate=0x08000000;
 int radius=7;
 protected override bool ShowWithoutActivation { get { return true; } }
 protected override CreateParams CreateParams {
  get {
   var p=base.CreateParams;
   p.ExStyle |= Transparent|ToolWindow|Layered|NoActivate;
   return p;
  }
 }
 public ClickMarker(){
  FormBorderStyle=FormBorderStyle.None;
  ShowInTaskbar=false;
  StartPosition=FormStartPosition.Manual;
  AutoScaleMode=AutoScaleMode.None;
  BackColor=TransparencyKey=Color.Magenta;
  TopMost=true;
  DoubleBuffered=true;
 }
 protected override void OnPaint(PaintEventArgs e){
  var g=e.Graphics;
  g.TranslateTransform(ClientSize.Width/2,ClientSize.Height/2);
  g.ScaleTransform(ClientSize.Width/56f,ClientSize.Height/56f);
  using(var edge=new Pen(Color.White,4))
  using(var ring=new Pen(Color.FromArgb(0,138,189),2)){
   g.DrawEllipse(edge,-radius,-radius,2*radius,2*radius);
   g.DrawEllipse(ring,-radius,-radius,2*radius,2*radius);
   Point[] arrow={new Point(0,0),new Point(4,20),new Point(8,14),new Point(14,23),new Point(18,20),new Point(12,11),new Point(20,10)};
   g.DrawPolygon(edge,arrow);
   g.FillPolygon(Brushes.MidnightBlue,arrow);
  }
 }
 public static void Pulse(IntPtr h,int owner,int x,int y){
  if(Native.GetForegroundWindow()!=h || Native.Owner(h)!=owner || !Native.Ready())return;
  Native.Rect b;
  if(!Native.GetWindowRect(h,out b)||x<b.L||x>=b.R||y<b.T||y>=b.B)return;
  int half=28*Math.Min(384,Math.Max(96,Native.Scale(h)))/96;
  using(var marker=new ClickMarker()){
   marker.Bounds=new Rectangle(x-half,y-half,half*2,half*2);
   marker.Show();
   var t=System.Diagnostics.Stopwatch.StartNew();
   do {
    if(Native.GetForegroundWindow()!=h || !Native.Ready())break;
    marker.radius=7+Math.Min(15,(int)t.ElapsedMilliseconds/12);
    marker.Refresh();
    Application.DoEvents();
    System.Threading.Thread.Sleep(16);
   } while(t.ElapsedMilliseconds<190);
  }
 }
}
'@
$context=[Native]::DPI()
if($context -eq 'unknown'){Fail 'DPI_UNAVAILABLE'}
function CheckStop{
 if(!( [Native]::Ready()) -or (Test-Path -LiteralPath (Join-Path $env:LOCALAPPDATA 'Reinor\STOP'))){Fail 'LOCKED_OR_STOPPED'}
}
CheckStop
function Info([IntPtr]$h){
 $r=New-Object Native+Rect
 if(![Native]::GetWindowRect($h,[ref]$r)){return}
 $id=[Native]::Owner($h)
 $p=Get-Process -Id $id -ErrorAction SilentlyContinue
 if(!$p){return}
 $dpi=[Native]::Scale($h)
 $monitor=[Windows.Forms.Screen]::FromHandle($h)
 $b=$monitor.Bounds
 [ordered]@{window_id=$h.ToInt64();pid=$id;package=$p.ProcessName;title=[Native]::Title($h);active=($h -eq [Native]::GetForegroundWindow());session=$p.SessionId;minimized=[Native]::IsIconic($h);display=$monitor.DeviceName;monitor=@($b.X,$b.Y,$b.Width,$b.Height);dpi_context=$context;dpi=$dpi;scale=$(if($dpi){$dpi/96});bounds=@($r.L,$r.T,$r.R,$r.B)}
}
if($q.op -in 'list','wait'){
 $sw=[Diagnostics.Stopwatch]::StartNew()
 do{
 $windows=@(foreach($wh in [Native]::List()){$info=Info $wh;if($info -and (!$q.package -or $info.package -eq $q.package) -and (!$q.window_id -or $info.window_id -eq $q.window_id)){$info}})
 if($windows.Count -or $q.op -eq 'list'){Emit @{windows=$windows;units='physical_px'}}
 Start-Sleep -Milliseconds 150
 }while($sw.ElapsedMilliseconds -lt $q.wait_ms)
 Fail 'WINDOW_TIMEOUT'
}
$h=[Native]::GetForegroundWindow()
if($q.window_id){$h=[IntPtr]([long]$q.window_id)}
$info=Info $h
if(!$info -or ($q.pid -and $q.pid -ne $info.pid) -or ($q.package -and $q.package -cne $info.package)){Fail 'WINDOW_MISMATCH'}
$ownerId=$info.pid
function Guard{
 CheckStop
 if([Native]::Owner($h) -ne $ownerId){Fail 'WINDOW_GONE'}
 if([Native]::GetForegroundWindow() -ne $h){Fail 'FOCUS_DENIED'}
}
if($q.op -eq 'activate'){
 if($info.minimized){[void][Native]::ShowWindowAsync($h,9);Start-Sleep -Milliseconds 180}
 [void][Native]::SetForegroundWindow($h);Start-Sleep -Milliseconds 180;Guard;Emit (Info $h)
}
function Capture($out){
 $b=$out.bounds;$w=$b[2]-$b[0];$height=$b[3]-$b[1]
 if($out.minimized -or $w -lt 2 -or $height -lt 2 -or $w*$height -gt 32000000){Fail 'CAPTURE_UNAVAILABLE'}
 $bmp=New-Object Drawing.Bitmap $w,$height
 $g=[Drawing.Graphics]::FromImage($bmp);$dc=$g.GetHdc()
 try{$ok=[Native]::PrintWindow($h,$dc,2)}finally{$g.ReleaseHdc($dc);$g.Dispose()}
 if(!$ok -or [Native]::Owner($h) -ne $ownerId -or ((Info $h).bounds -join ',') -ne ($b -join ',')){Fail 'CAPTURE_FAILED'}
 $x=$b[0];$y=$b[1]
 if($q.crop){
 $c=$q.crop
 if($c.left -lt $x -or $c.top -lt $y -or $c.right -gt $b[2] -or $c.bottom -gt $b[3] -or $c.left -ge $c.right -or $c.top -ge $c.bottom){Fail 'INVALID_CROP'}
 $w=$c.right-$c.left;$height=$c.bottom-$c.top
 $rect=New-Object Drawing.Rectangle ($c.left-$x),($c.top-$y),$w,$height
 $bmp=$bmp.Clone($rect,$bmp.PixelFormat);$x=$c.left;$y=$c.top
 }
 $sample=New-Object Drawing.Bitmap $bmp,32,32
 $color=$sample.GetPixel(0,0).ToArgb();$flat=$true
 for($i=0;$i -lt 32 -and $flat;$i++){for($j=0;$j -lt 32;$j++){if($sample.GetPixel($i,$j).ToArgb() -ne $color){$flat=$false;break}}}
 if($flat){Fail 'EMPTY_CAPTURE'}
 $limit=if($q.max_width){$q.max_width}else{1600}
 $width=[Math]::Min([int]$limit,[int]$w)
 $img=New-Object Drawing.Bitmap $bmp,$width,([Math]::Max(1,[int]($height*$width/$w)))
 $stream=New-Object IO.MemoryStream
 if($q.op -eq 'capture' -and $q.pid){
 $img.Save($stream,[Drawing.Imaging.ImageFormat]::Png)
 $out.mime_type='image/png'
}else{$img.Save($stream,[Drawing.Imaging.ImageFormat]::Jpeg)}
 if($stream.Length -gt 3145728){Fail 'IMAGE_TOO_LARGE'}
 $out.captured_at=[DateTime]::UtcNow.ToString('o');$out.units='physical_px';$out.image=[Convert]::ToBase64String($stream.ToArray());$out.origin_x=$x;$out.origin_y=$y;$out.physical_width=$w;$out.physical_height=$height;$out.width=$img.Width;$out.height=$img.Height
}
if($q.op -eq 'capture'){Capture $info;CheckStop;Emit $info}
Guard
function Snapshot{
 Guard
 $view=Info $h
 if(!$view){Fail 'WINDOW_GONE'}
 $root=[Windows.Automation.AutomationElement]::FromHandle($h)
 $walker=[Windows.Automation.TreeWalker]::ControlViewWalker
 $todo=New-Object Collections.Queue
 if($root){$todo.Enqueue($root)}
 $script:objects=@{};$nodes=New-Object Collections.ArrayList
 $count=0
 while($todo.Count -gt 0 -and $count -lt 250){
 $a=$todo.Dequeue();$count++
 try{
 $v=$a.Current
 if($v.IsPassword){continue}
 $child=$walker.GetFirstChild($a)
 while($child -and ($todo.Count+$count) -lt 250){$todo.Enqueue($child);$child=$walker.GetNextSibling($child)}
 if($v.IsOffscreen -or $v.BoundingRectangle.IsEmpty){continue}
 $b=$v.BoundingRectangle
 $label=[string]$v.Name
 if($label.Length -gt 256){$label=$label.Substring(0,256)}
 $n=[ordered]@{text=$label;class=$v.ClassName;resource_id=$v.AutomationId;role=$v.ControlType.ProgrammaticName;focused=$v.HasKeyboardFocus;editable=($v.ControlType -eq [Windows.Automation.ControlType]::Edit);enabled=$v.IsEnabled;bounds=@($b.Left,$b.Top,$b.Right,$b.Bottom)}
 $n.ref=[string]$nodes.Count+':'+(HashText (($a.GetRuntimeId() -join ',')+(ConvertTo-Json -InputObject $n -Compress)))
 $script:objects[$n.ref]=$a
 [void]$nodes.Add($n)
 }catch [Windows.Automation.ElementNotAvailableException]{continue}
 }
 $view.nodes=$nodes.ToArray();$view.truncated=($count -ge 250)
 $view.state=HashText (ConvertTo-Json -InputObject $view -Depth 6 -Compress)
 Guard
 return $view
}
$before=Snapshot
$point=$null
$watch=[Diagnostics.Stopwatch]::StartNew()
if($q.op -ne 'observe'){
 if(!$q.window_id -or ($before.state -cne $q.expected_state -and $before.state -cne $q.state)){Fail 'STALE_STATE'}
 if($q.dynamic_ref){Fail 'DYNAMIC_REF_UNAVAILABLE'}
 Guard
 if($q.op -eq 'key'){
 $map=@{ENTER='{ENTER}';HOME='{HOME}';BACK='{BACKSPACE}'}
 if(!$map.ContainsKey($q.key)){Fail 'KEY_REJECTED'}
 [Windows.Forms.SendKeys]::SendWait($map[$q.key])
 }elseif($null -ne $q.x){
 if($null -eq $q.y -or $q.op -notin 'tap','scroll','right_click','double_click'){Fail 'UNSUPPORTED_POINTER'}
 if(![Native]::PointAction($h,$ownerId,$q.x,$q.y,$q.op,[int]$q.delta)){Fail 'INJECTION_REJECTED'}
 if($q.op -ne 'scroll'){$point=@($q.x,$q.y)}
 }else{
 $targets=@($before.nodes|Where-Object {(!$q.ref -or $_.ref -ceq $q.ref) -and (!$q.text -or $_.text -ceq $q.text) -and (!$q.resource_id -or $_.resource_id -ceq $q.resource_id) -and (!$q.class -or $_.class -ceq $q.class) -and (!$q.editable -or $_.editable) -and (!$q.focused -or $_.focused)})
 if($targets.Count -ne 1 -or !$targets[0].enabled){Fail 'TARGET_NOT_UNIQUE'}
 $a=$objects[$targets[0].ref];Guard
 if($a.Current.IsPassword){Fail 'PRIVATE_FIELD'}
 if($q.op -eq 'tap'){
 $pattern=$null
 if($a.TryGetCurrentPattern([Windows.Automation.InvokePattern]::Pattern,[ref]$pattern)){$pattern.Invoke()}
 elseif($a.Current.ClassName -match '^(Button$|WindowsForms[0-9]+\.BUTTON\.)' -and $a.Current.NativeWindowHandle){
 if(![Native]::Button($h,$ownerId,[IntPtr]$a.Current.NativeWindowHandle)){Fail 'INJECTION_REJECTED'}
 }else{Fail 'INVOKE_UNAVAILABLE'}
 $b=$targets[0].bounds
 $point=@((($b[0]+$b[2])/2),(($b[1]+$b[3])/2))
 }
 elseif($q.op -eq 'input'){$a.GetCurrentPattern([Windows.Automation.ValuePattern]::Pattern).SetValue($q.value)}
 else{Fail 'UNSUPPORTED_ACTION'}
 }
 $script:accepted=$true
 # Feedback cannot change acceptance or initiate a retry.
 if($point -and $env:REINOR_CLICK_MARKER -ne '0'){
  CheckStop
  try{[ClickMarker]::Pulse($h,$ownerId,$point[0],$point[1])}catch{}
 }
}
$timeout=if($q.wait_ms){$q.wait_ms}elseif($accepted){2000}else{0}
do{
 if($accepted -or $watch.ElapsedMilliseconds -gt 20){Start-Sleep -Milliseconds 100;$view=Snapshot}else{$view=$before}
 $match=(!$q.wait_text -or $view.nodes.text -ccontains $q.wait_text) -and (!$q.wait_id -or $view.nodes.resource_id -ccontains $q.wait_id) -and (!$q.wait_gone -or $view.nodes.text -cnotcontains $q.wait_gone)
 if($accepted){$match=$match -and $view.state -ne $before.state}
 if($q.since){$match=$match -and $view.state -ne $q.since}
 if($match){break}
}while($watch.ElapsedMilliseconds -lt $timeout)
$view.matched=[bool]$match;$view.action_accepted=$accepted;$view.wait_ms=$watch.ElapsedMilliseconds
if(!$match -and $accepted){$view.error='WAIT_TIMEOUT'}
if($q.read_ref){
 $a=$objects[$q.read_ref];if(!$a -or $a.Current.IsPassword){Fail 'STALE_REF'}
 $txt=[string]$a.Current.Name
 $n=if($q.limit){$q.limit}else{256}
 $view.segment=-join ([regex]::Matches($txt,'[\uD800-\uDBFF][\uDC00-\uDFFF]|[\s\S]')|Select-Object -Skip ([int]$q.offset) -First $n|ForEach-Object {$_.Value})
 $view.Remove('nodes')
}
if($q.since -eq $view.state){$view.Remove('nodes');$view.unchanged=$true}
if($q.screenshot){Capture $view;Guard}
Emit $view
}catch{Fail 'WINDOW_ACCESS_DENIED'}
