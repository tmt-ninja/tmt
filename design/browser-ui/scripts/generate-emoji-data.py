"""Pack the pinned Unicode Emoji 17.0 catalogue and CLDR 48 annotations.

Download the files using the URLs in SOURCES into one directory, then run
python3 design/browser-ui/scripts/generate-emoji-data.py DIRECTORY.
"""

import hashlib
import json
import sys
import xml.etree.ElementTree as ET
from pathlib import Path

CLDR = "https://raw.githubusercontent.com/unicode-org/cldr/release-48/"
SOURCES = {
    "emoji-test.txt": (
        "https://www.unicode.org/Public/17.0.0/emoji/emoji-test.txt",
        "1d8a944f88d7952f7ef7c5167fef3c67995bcae24543949710231b03a201acda",
    ),
    "annotations-en.xml": (
        CLDR + "common/annotations/en.xml",
        "8511aadd046fdba2f0ffe590266ced8bbf48175ad139b2675d85d7141057b235",
    ),
    "annotations-zh_Hant.xml": (
        CLDR + "common/annotations/zh_Hant.xml",
        "1aa9491be56437a69b1b9833dc84ec65a38fcce093810bf60ed64f179e5dfcd9",
    ),
    "annotationsDerived-en.xml": (
        CLDR + "common/annotationsDerived/en.xml",
        "d76bd041c8c9e7b00b716aff8b7d9dbf509877010e191d5efd068be2553e066e",
    ),
    "annotationsDerived-zh_Hant.xml": (
        CLDR + "common/annotationsDerived/zh_Hant.xml",
        "501e3ac6e138122f4a27d22bf85fdac3f6da590ee12a5c738f6651babaf502c6",
    ),
}
GROUPS = [
    "Smileys & Emotion", "People & Body", "Animals & Nature", "Food & Drink",
    "Activities", "Travel & Places", "Objects", "Symbols", "Flags",
]
DESTINATION = Path(__file__).resolve().parents[1] / "src/emoji-picker/emoji-data.json"


def read_sources(directory):
    sources = {}
    for name, (url, expected) in SOURCES.items():
        data = (directory / name).read_bytes()
        if hashlib.sha256(data).hexdigest() != expected:
            raise ValueError(f"{name} checksum differs from {url}")
        sources[name] = data
    return sources


def emoji_key(emoji):
    return emoji.replace("\ufe0f", "")


def annotations(sources, language):
    result = {}
    for section in ("annotationsDerived", "annotations"):
        for node in ET.fromstring(sources[f"{section}-{language}.xml"]).findall(".//annotation"):
            value = (node.text or "").strip()
            if value and value != "↑↑↑":
                result.setdefault(emoji_key(node.attrib["cp"]), {})[node.get("type", "keywords")] = value
    return result


def searchable(emoji, english, chinese, fallback):
    en = english.get(emoji_key(emoji), {})
    zh = chinese.get(emoji_key(emoji), {})
    name = en.get("tts", fallback)
    localized = zh.get("tts", "")
    terms = [*en.get("keywords", "").split(" | "), *zh.get("keywords", "").split(" | ")]
    return name, localized, " | ".join(dict.fromkeys(term for term in terms if term and term not in (name, localized)))


def pack(sources):
    english = annotations(sources, "en")
    chinese = annotations(sources, "zh_Hant")
    groups = [[] for _ in GROUPS]
    rows = {}
    variants = []
    group = None
    for line in sources["emoji-test.txt"].decode().splitlines():
        if line.startswith("# group: "):
            group_name = line.removeprefix("# group: ")
            group = GROUPS.index(group_name) if group_name in GROUPS else None
        if group is None or line.startswith("#") or "; fully-qualified" not in line:
            continue
        code, info = line.split(";", 1)
        emoji = "".join(chr(int(point, 16)) for point in code.split())
        fallback = info.split("#", 1)[1].split(maxsplit=2)[2]
        tones = [ord(char) - 0x1F3FA for char in emoji if 0x1F3FB <= ord(char) <= 0x1F3FF]
        if tones:
            base = "".join(char for char in emoji if not 0x1F3FB <= ord(char) <= 0x1F3FF)
            variants.append((group, emoji, fallback, tones, emoji_key(base)))
        else:
            row = [emoji, *searchable(emoji, english, chinese, fallback)]
            groups[group].append(row)
            rows[emoji_key(emoji)] = row
    for group, emoji, fallback, tones, base in variants:
        row = rows.get(base)
        if row and len(set(tones)) == 1:
            if len(row) == 4:
                row.append({})
            row[4][str(tones[0])] = emoji
        else:
            groups[group].append([emoji, *searchable(emoji, english, chinese, fallback)])
    return groups


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit(__doc__)
    groups = pack(read_sources(Path(sys.argv[1])))
    DESTINATION.write_text(json.dumps(groups, ensure_ascii=False, separators=(",", ":")) + "\n", encoding="utf-8")
