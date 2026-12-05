"""Regenerate the Strict OOXML fixtures; requires python-docx, openpyxl, python-pptx."""

from datetime import datetime, timezone
from io import BytesIO
from pathlib import Path
import re
from xml.etree import ElementTree as ET
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

from docx import Document
from docx.oxml import OxmlElement
from docx.opc.constants import RELATIONSHIP_TYPE
from docx.oxml.ns import qn
from openpyxl import Workbook
from pptx import Presentation
from pptx.util import Inches


ROOT = Path(__file__).parent
TARGET = "https://example.test/strict"
AUTHOR = "File2x Test Fixture"
CREATED = datetime(2026, 10, 27, tzinfo=timezone.utc)
NAMESPACES = {
    "http://schemas.openxmlformats.org/officeDocument/2006/relationships":
        "http://purl.oclc.org/ooxml/officeDocument/relationships",
    **{
        f"http://schemas.openxmlformats.org/{kind}/2006/main":
            f"http://purl.oclc.org/ooxml/{kind}/main"
        for kind in ("wordprocessingml", "spreadsheetml", "presentationml", "drawingml")
    },
}


def strip_part_references(content, discard):
    root = ET.fromstring(content)
    removed = False
    for element in list(root):
        if discard(element.attrib):
            root.remove(element)
            removed = True
    if not removed:
        return content
    ET.register_namespace("", root.tag.split("}")[0][1:])
    return ET.tostring(root, encoding="UTF-8", xml_declaration=True)


def save_strict(name, document):
    buffer = BytesIO()
    document.save(buffer)
    with ZipFile(buffer) as source, ZipFile(ROOT / name, "w") as destination:
        names = source.namelist()
        discarded = {
            name for name in names
            if name.startswith(("docProps/thumbnail.", "ppt/printerSettings/"))
        }
        unused_extensions = (
            {Path(name).suffix.lstrip(".").lower() for name in discarded}
            - {Path(name).suffix.lstrip(".").lower() for name in names if name not in discarded}
        )
        for entry in source.infolist():
            if entry.filename in discarded:
                continue
            content = source.read(entry)
            if entry.filename == "[Content_Types].xml":
                content = strip_part_references(
                    content,
                    lambda attrs: attrs.get("PartName", "").lstrip("/") in discarded
                    or attrs.get("Extension", "").lower() in unused_extensions,
                )
            elif entry.filename.endswith(".rels"):
                content = strip_part_references(
                    content,
                    lambda attrs: attrs.get("Type", "").endswith(("/thumbnail", "/printerSettings")),
                )
            if entry.filename.endswith((".xml", ".rels")):
                for transitional, strict in NAMESPACES.items():
                    content = content.replace(transitional.encode(), strict.encode())
            if entry.filename == "docProps/core.xml":
                content = re.sub(
                    rb'(<dcterms:(?:created|modified)[^>]*>)[^<]*',
                    rb'\g<1>2026-10-27T00:00:00Z', content,
                )
            info = ZipInfo(entry.filename, (2026, 10, 27, 0, 0, 0))
            info.compress_type = ZIP_DEFLATED
            destination.writestr(info, content)


document = Document()
document.core_properties.author = AUTHOR
document.core_properties.last_modified_by = AUTHOR
document.core_properties.created = document.core_properties.modified = CREATED
paragraph = document.add_paragraph()
link = OxmlElement("w:hyperlink")
link.set(qn("r:id"), paragraph.part.relate_to(TARGET, RELATIONSHIP_TYPE.HYPERLINK, True))
run = OxmlElement("w:r")
text = OxmlElement("w:t")
text.text = "Strict Office hyperlink"
run.append(text)
link.append(run)
paragraph._p.append(link)
save_strict("hyperlink.docx", document)

workbook = Workbook()
workbook.properties.creator = workbook.properties.lastModifiedBy = AUTHOR
workbook.properties.created = workbook.properties.modified = CREATED
cell = workbook.active["A1"]
cell.value = "Strict Office hyperlink"
cell.hyperlink = TARGET
workbook.active.column_dimensions["A"].width = 30
save_strict("hyperlink.xlsx", workbook)

presentation = Presentation()
presentation.core_properties.author = AUTHOR
presentation.core_properties.last_modified_by = AUTHOR
presentation.core_properties.created = presentation.core_properties.modified = CREATED
slide = presentation.slides.add_slide(presentation.slide_layouts[6])
run = slide.shapes.add_textbox(Inches(1), Inches(1), Inches(6), Inches(1)).text_frame.paragraphs[0].add_run()
run.text = "Strict Office hyperlink"
run.hyperlink.address = TARGET
save_strict("hyperlink.pptx", presentation)
