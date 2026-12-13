package openat

// Office/WPS 自动化脚本（Windows PowerShell 5.1：它有 Marshal.GetActiveObject，可以用已经开着的 Word/Excel）。
// 参数从环境变量传入（ZZ_PROGID、ZZ_FILE、ZZ_TEXT……），不拼进脚本或命令行。文件打开后输出一行 opened，
// 定位到了再输出 found：调用方据此判断失败时要不要改用普通打开（避免打开两次）。WPS 的 KWps/KET/KWPP
// 接口与 Office 的对象模型兼容。
const scriptHead = `$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$path = $env:ZZ_FILE; $text = $env:ZZ_TEXT; $prog = $env:ZZ_PROGID
$app = $null
try { $app = [Runtime.InteropServices.Marshal]::GetActiveObject($prog) } catch { $app = New-Object -ComObject $prog }
function Front($title) { try { (New-Object -ComObject WScript.Shell).AppActivate($title) | Out-Null } catch {} }
`

// wordScript：打开文档，从头查找第 ZZ_NTH+1 处 ZZ_TEXT（找不到第几处时退回第一处），选中并滚动到那里。
const wordScript = scriptHead + `$app.Visible = $true
$doc = $null
foreach ($d in $app.Documents) { if ($d.FullName -eq $path) { $doc = $d; break } }
if (-not $doc) { $doc = $app.Documents.Open($path) }
'opened'
$doc.Activate()
function FindNth($n) {
  $r = $doc.Content
  $f = $r.Find
  $f.ClearFormatting()
  $f.Text = $text.Replace('^', '^^')
  $f.Forward = $true
  $f.Wrap = 0
  $f.MatchCase = $false
  $f.MatchWildcards = $false
  for ($i = 0; $i -le $n; $i++) { if (-not $f.Execute()) { return $null } }
  return $r
}
$r = FindNth ([int]$env:ZZ_NTH)
if (-not $r -and [int]$env:ZZ_NTH -gt 0) { $r = FindNth 0 }
if ($r) {
  $r.Select()
  try { $app.ActiveWindow.ScrollIntoView($app.Selection.Range, $true) } catch {}
  'found'
}
try { $app.Activate() } catch {}
Front $doc.Name
`

// excelScript：打开工作簿，切到工作表并选中单元格；没有单元格时在各工作表里查找 ZZ_TEXT。
const excelScript = scriptHead + `$app.Visible = $true
try { $app.UserControl = $true } catch {}
$wb = $null
foreach ($w in $app.Workbooks) { if ($w.FullName -eq $path) { $wb = $w; break } }
if (-not $wb) { $wb = $app.Workbooks.Open($path) }
'opened'
$wb.Activate()
$done = $false
if ($env:ZZ_SHEET) {
  try {
    $ws = $wb.Worksheets.Item($env:ZZ_SHEET)
    $ws.Activate()
    if ($env:ZZ_CELL) { $ws.Range($env:ZZ_CELL).Select(); $done = $true }
  } catch {}
}
if (-not $done -and $text) {
  $miss = [Type]::Missing
  foreach ($ws in $wb.Worksheets) {
    $c = $ws.UsedRange.Find($text, $miss, -4163, 2)
    if ($c) { $ws.Activate(); $c.Select(); $done = $true; break }
  }
}
if ($done) { 'found' }
Front $wb.Name
`

// pptScript：打开演示文稿，跳到第 ZZ_SLIDE 张幻灯片。
const pptScript = scriptHead + `$pres = $null
foreach ($p in $app.Presentations) { if ($p.FullName -eq $path) { $pres = $p; break } }
if (-not $pres) { $pres = $app.Presentations.Open($path) }
'opened'
$n = [int]$env:ZZ_SLIDE
$win = $pres.Windows.Item(1)
$win.Activate()
if ($n -gt 0 -and $n -le $pres.Slides.Count) { $win.View.GotoSlide($n); 'found' }
Front $pres.Name
`
