"""Read physical PDF page text from stdin without OCR or network requests."""

import json
import sys

from pypdfium2 import PYPDFIUM_INFO, PdfDocument


def pdfium_text(document, index):
    page = document[index]
    text_page = page.get_textpage()
    try:
        return text_page.get_text_range()
    finally:
        text_page.close()
        page.close()


def collect(document, page_limit, text_limit):
    count = len(document)
    if not 1 <= count <= page_limit:
        raise SystemExit(4)
    pages = []
    for number in range(1, count + 1):
        value = pdfium_text(document, number - 1)
        text_limit -= len(value.encode("utf-8"))
        if text_limit < 0:
            raise SystemExit(4)
        pages.append({"page": number, "text": value})
    return {"page_count": count, "pages": pages}


page_limit, text_limit = map(int, sys.argv[1:])
if PYPDFIUM_INFO.version != "5.15.2":
    raise SystemExit(2)
document = PdfDocument(sys.stdin.buffer.read())
try:
    result = collect(document, page_limit, text_limit)
finally:
    document.close()
sys.stdout.buffer.write(json.dumps(result, ensure_ascii=False).encode("utf-8"))
