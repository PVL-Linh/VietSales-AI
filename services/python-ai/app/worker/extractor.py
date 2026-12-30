from dataclasses import dataclass
import io
from pathlib import Path

from docx import Document
from pypdf import PdfReader


@dataclass(frozen=True)
class ExtractedChunk:
    chunk_index: int
    heading: str
    content: str


def extract_sections(file_name: str, data: bytes) -> list[tuple[str, str]]:
    ext = Path(file_name).suffix.lower()
    if ext == ".pdf":
        return _extract_pdf_sections(data)
    if ext == ".docx":
        return _extract_docx_sections(data)
    raise ValueError(f"unsupported document extension: {ext}")


def _extract_pdf_sections(data: bytes) -> list[tuple[str, str]]:
    reader = PdfReader(io.BytesIO(data))
    sections: list[tuple[str, str]] = []
    for idx, page in enumerate(reader.pages, start=1):
        text = (page.extract_text() or "").strip()
        if text:
            sections.append((f"Page {idx}", text))
    return sections


def _extract_docx_sections(data: bytes) -> list[tuple[str, str]]:
    doc = Document(io.BytesIO(data))
    sections: list[tuple[str, str]] = []
    current_heading = "Overview"
    buffer: list[str] = []

    for para in doc.paragraphs:
        text = para.text.strip()
        if not text:
            continue
        style_name = (para.style.name or "").lower() if para.style else ""
        if style_name.startswith("heading"):
            if buffer:
                sections.append((current_heading, "\n".join(buffer)))
                buffer = []
            current_heading = text
        else:
            buffer.append(text)

    if buffer:
        sections.append((current_heading, "\n".join(buffer)))
    return sections


def chunk_sections(
    sections: list[tuple[str, str]],
    max_words: int = 500,
    overlap_words: int = 60,
) -> list[ExtractedChunk]:
    chunks: list[ExtractedChunk] = []
    step = max(1, max_words - overlap_words)
    chunk_idx = 0

    for heading, body in sections:
        words = body.split()
        if not words:
            continue
        if len(words) <= max_words:
            chunks.append(ExtractedChunk(chunk_index=chunk_idx, heading=heading, content=" ".join(words)))
            chunk_idx += 1
            continue

        start = 0
        while start < len(words):
            window = words[start : start + max_words]
            chunks.append(ExtractedChunk(chunk_index=chunk_idx, heading=heading, content=" ".join(window)))
            chunk_idx += 1
            if start + max_words >= len(words):
                break
            start += step

    return chunks


def extract_and_chunk(file_name: str, data: bytes, max_words: int = 500, overlap_words: int = 60) -> list[ExtractedChunk]:
    sections = extract_sections(file_name, data)
    return chunk_sections(sections, max_words=max_words, overlap_words=overlap_words)
