#!/usr/bin/env python3
"""生成带图片的老格式测试样本（Office 文件里的图片 OCR），提交到 testdata/legacy。
用法: python3 tools/make_image_fixtures.py testdata/legacy
依赖: python-docx openpyxl python-pptx Pillow，以及 soffice。
每个文件里有两张够大的图（一张 PNG、一张 JPEG）和一个小图标（应跳过）；同一张图用两次（应只认一次）。
"""
import os, shutil, subprocess, sys, tempfile
from PIL import Image, ImageDraw

out = sys.argv[1]
os.makedirs(out, exist_ok=True)
work = tempfile.mkdtemp()
so = shutil.which("soffice") or shutil.which("libreoffice")
if not so:
    sys.exit("需要 soffice")

def picture(name, size, color, fmt):
    im = Image.new("RGB", size, "white")
    d = ImageDraw.Draw(im)
    for y in range(20, size[1] - 20, 30):
        d.rectangle([20, y, size[0] - 20, y + 8], fill=color)
    p = os.path.join(work, name)
    im.save(p, fmt)
    return p

big1 = picture("扫描1.png", (480, 320), (0, 0, 0), "PNG")
big2 = picture("扫描2.jpg", (420, 300), (40, 40, 160), "JPEG")
icon = picture("图标.png", (32, 32), (200, 0, 0), "PNG")

import docx
from docx.shared import Cm
d = docx.Document()
d.add_paragraph("带图片的文档：正文文字。")
d.add_picture(big1, width=Cm(8))
d.add_paragraph("第二张图：")
d.add_picture(big2, width=Cm(8))
d.add_picture(icon, width=Cm(1))
d.add_picture(big1, width=Cm(4))  # 同一张图再用一次
d.save(f"{work}/图片.docx")

import openpyxl
from openpyxl.drawing.image import Image as XLImage
wb = openpyxl.Workbook()
ws = wb.active
ws.title = "扫描件"
ws["A1"] = "带图片的表格"
ws.add_image(XLImage(big1), "B3")
ws.add_image(XLImage(icon), "H3")
ws2 = wb.create_sheet("附件")
ws2["A1"] = "第二个工作表"
ws2.add_image(XLImage(big2), "B3")
wb.save(f"{work}/图片.xlsx")

import pptx
from pptx.util import Inches
pr = pptx.Presentation()
s = pr.slides.add_slide(pr.slide_layouts[5])
s.shapes.title.text = "带图片的演示文稿"
s.shapes.add_picture(big1, Inches(1), Inches(2), width=Inches(4))
s.shapes.add_picture(icon, Inches(6), Inches(2), width=Inches(0.5))
s2 = pr.slides.add_slide(pr.slide_layouts[5])
s2.shapes.title.text = "第二张"
s2.shapes.add_picture(big2, Inches(1), Inches(2), width=Inches(4))
pr.save(f"{work}/图片.pptx")

def conv(src, fmt):
    subprocess.run([so, "--headless", "--convert-to", fmt, "--outdir", work, src], check=True, capture_output=True)

conv(f"{work}/图片.docx", "doc")
conv(f"{work}/图片.xlsx", "xls")
conv(f"{work}/图片.pptx", "ppt")
for n in ("图片.doc", "图片.xls", "图片.ppt"):
    shutil.copy(f"{work}/{n}", os.path.join(out, n))
    print(n, os.path.getsize(os.path.join(out, n)))
shutil.rmtree(work)
