#!/usr/bin/env python3
"""Hand-authored cases for the closed `blocks` value of a structured page (#6004).

An independent model of the contract rules in colab-v1.md ("Structured pages"), not either
implementation: the native validator (`blocks::schema`) and the browser fold validator
(`blocks.ts`) both run the file this writes, `blocks-v1.json`. Run without `--write` to check that
the committed file is what this script produces; `--write` regenerates it.
"""
import json
import pathlib
import sys

HERE = pathlib.Path(__file__).resolve().parent
OUT = HERE / "blocks-v1.json"
PAGES = HERE / "blocks-page-v1.json"
ATTACHMENTS = HERE / "block-attachments-v1.json"


def bid(n):
    return f"10000000-0000-4000-8000-{n:012}"


def rich(s, marks=None):
    return {"s": s, "marks": marks or []}


def block(kind, parent="root", pos="V", props=None, text=None, **extra):
    value = {"type": kind, "parent": parent, "pos": pos, "props": props or {}}
    if text is not None:
        value["text"] = text
    value.update(extra)
    return value


def para(text="hello", **kw):
    return block("paragraph", text=rich(text), **kw)


valid = []
invalid = []


def ok(name, blocks):
    valid.append({"name": name, "blocks": blocks})


def bad(name, blocks):
    invalid.append({"name": name, "blocks": blocks})


# ---- valid -------------------------------------------------------------------------------------
ok("an empty page", {})
ok("every type with its smallest value", {
    bid(1): block("paragraph", text=rich("")),
    bid(2): block("heading", pos="W", text=rich("Title")),
    bid(3): block("list", pos="X", text=rich("item")),
    bid(4): block("todo", pos="Y", text=rich("do it")),
    bid(5): block("table", pos="Z"),
    bid(6): block("card", pos="a"),
    bid(7): block("question", pos="b", text=rich("Which?")),
    bid(8): block("callout", pos="c", text=rich("Note")),
    bid(9): block("code", pos="d", text=rich("let x = 1;")),
    bid(10): block("image", pos="e"),
    bid(11): block("mockup", pos="f", props={"markup": "<tmt-ui-button>Go</tmt-ui-button>"}),
    bid(12): block("work-bundle", pos="g", props={"page": bid(500)}),
    bid(13): block("page-view", pos="h"),
    bid(14): block("chart", pos="i", props={"kind": "meter", "title": "t", "categories": ["a"], "series": [{"name": "Left", "values": [55]}]}),
    bid(15): block("diagram", pos="j", text=rich("flowchart LR\n  A --> B")),
    bid(16): block("quote", pos="k", text=rich("Quoted text", [{"from": 0, "to": 6, "mark": "bold"}])),
    bid(17): block("divider", pos="m"),
    bid(18): block("topic", pos="n", text=rich("Topic")),
})
ok("a topic heading, an H2 by default or by level", {
    bid(1): block("heading", props={"topic": True}, text=rich("Topic")),
    bid(2): block("heading", pos="W", props={"level": 2, "topic": True, "progress": "off"}, text=rich("Another")),
    bid(3): block("heading", pos="X", props={"level": 3, "topic": False}, text=rich("Not a topic")),
})
ok("a topic holds every block but a topic, a card too", {
    bid(1): block("topic", props={"code": "T-1000", "progress": "off", "owner": {"id": bid(700), "name": "n" * 128}}, text=rich("Launch", [{"from": 0, "to": 6, "mark": "bold"}])),
    bid(2): para(parent=bid(1)),
    bid(3): block("heading", parent=bid(1), pos="W", text=rich("An H2 in it")),
    bid(4): block("card", parent=bid(1), pos="X"),
    bid(5): block("table", parent=bid(4), props={"columns": [{"id": "a", "name": "A"}]}),
    bid(6): block("row", parent=bid(5), cells={"a": rich("deep")}),
    bid(7): block("question", parent=bid(1), pos="Y", text=rich("Which?")),
})
ok("an archived topic, the line that is left on the page", {
    bid(1): block("topic", props={"code": "T-1000", "archived": {"at": 9007199254740991, "by": "Ben"}}, text=rich("Launch")),
})
ok("an archived topic with a deleted block in it", {
    bid(1): block("topic", props={"archived": {"at": 1, "by": "Ben"}}, text=rich("Launch")),
    bid(2): para(parent=bid(1), deleted=1),
    bid(3): block("card", parent=bid(1), pos="W", deleted=1),
    bid(4): para(parent=bid(3)),
})
ok("props at their edges", {
    bid(1): block("heading", props={"level": 3, "progress": "done"}, text=rich("h")),
    bid(2): block("list", pos="W", props={"style": "number", "indent": 2}, text=rich("x")),
    bid(3): block("todo", pos="X", props={"checked": True, "assignee": "a" * 128, "due": "2026-12-31", "thread": bid(9), "indent": 0}, text=rich("t")),
    bid(4): block("card", pos="Y", props={"variant": "section", "title": "t" * 256, "meta": "m" * 128, "collapsible": True, "collapsed": False}),
    bid(5): block("question", pos="Z", props={"kind": "multiple", "agent": "gui-4", "choices": ["a"] * 20, "other": True, "otherMax": 2000, "state": "answered", "answer": "yes", "description": "why\n" + "d" * 1996}, text=rich("?")),
    bid(6): block("callout", pos="a", props={"tone": "blocked", "label": "L", "heading": "H"}, text=rich("c")),
    bid(7): block("code", pos="b", props={"language": "rust", "filename": "lib.rs"}, text=rich("fn main() {}")),
    bid(8): block("work-bundle", pos="c", props={"page": bid(500), "number": 4294967295, "work": "w", "editable": True, "tickets": [{"label": "#1", "href": "https://github.com/tmt-ninja/tmt/issues/1"}] * 20}),
})
ok("a card holds blocks and a table holds rows", {
    bid(1): block("card", props={"title": "Notes"}),
    bid(2): para("inside", parent=bid(1)),
    bid(3): block("table", pos="W", props={"columns": [{"id": "a", "name": "A", "width": "narrow", "hideNarrow": True}, {"id": "b", "name": "B"}], "header": True, "density": "compact"}),
    bid(4): block("row", parent=bid(3), pos="V", cells={"a": rich("one"), "b": rich("two", [{"from": 0, "to": 3, "mark": "bold"}])}),
    bid(5): block("row", parent=bid(3), pos="W", cells={}),
})
ok("a tombstone keeps its place", {
    bid(1): para("gone", deleted=1700000000000),
    bid(2): block("card", pos="W", deleted=9007199254740991),
    bid(3): para("child of a deleted card", parent=bid(2)),
})
ok("marks in scalar values, sorted and merged", {
    bid(1): block("paragraph", text=rich("a🐈b link", [
        {"from": 0, "to": 3, "mark": "bold"},
        {"from": 1, "to": 2, "mark": "italic"},
        {"from": 1, "to": 3, "mark": "code"},
        {"from": 4, "to": 6, "mark": "agent", "value": "gui-4"},
        {"from": 4, "to": 8, "mark": "link", "value": "https://example.com/a"},
        {"from": 6, "to": 8, "mark": "block", "value": bid(9)},
    ])),
})
ok("strike, underline, colour and highlight, in mark order on a tie (#7218)", {
    bid(1): block("paragraph", text=rich("old new red", [
        {"from": 0, "to": 3, "mark": "strike"},
        {"from": 4, "to": 7, "mark": "underline"},
        {"from": 4, "to": 7, "mark": "highlight", "value": "yellow"},
        {"from": 8, "to": 11, "mark": "bold"},
        {"from": 8, "to": 11, "mark": "color", "value": "red"},
    ])),
})

ok("a block mark naming a block on another page", {
    bid(1): block("paragraph", text=rich("see it", [
        {"from": 4, "to": 6, "mark": "block", "value": f"{bid(8)}/{bid(9)}"},
    ])),
})
ok("two links side by side with different values stay separate", {
    bid(1): block("paragraph", text=rich("abcd", [
        {"from": 0, "to": 2, "mark": "link", "value": "https://a.example/"},
        {"from": 2, "to": 4, "mark": "link", "value": "https://b.example/"},
    ])),
})
ok("text with line feeds and tabs", {
    bid(1): block("code", text=rich("a\n\tb")),
})
ok("image sources and file links in every allowed scheme", {
    bid(1): block("image", props={"images": [{"src": "https://example.com/a.png"}, {"src": "colab-attachment:abcdef01"}, {"src": "colab-attachment:30000000-0000-4000-8000-00000000000a"}]}),
    bid(2): block("image", pos="W", props={"variant": "file", "files": [{"name": "a", "href": "https://example.com/a.pdf"}, {"name": "b", "href": "http://example.com/b.pdf"}, {"name": "c", "href": "mailto:a@example.com"}, {"name": "d", "href": "colab-attachment:abcdef01"}, {"name": "e", "href": "colab-attachment:30000000-0000-4000-8000-00000000000a"}, {"name": "f"}]}),
})
ok("image, mockup and page-view props", {
    bid(1): block("image", props={"images": [{"src": "colab-attachment:abcdef01", "alt": "a", "caption": "c", "tag": "t", "filename": "f.png", "status": "loading"}], "files": [{"name": "n.pdf", "size": "1 KB", "type": "pdf", "href": "colab-attachment:abcdef01"}], "layout": "grid", "size": "l", "variant": "file"}),
    bid(2): block("mockup", pos="W", props={"system": "tmt-gui", "lock": "follow", "preset": "custom", "width": 4000, "height": 0, "toolbarLabels": "a,b", "markup": "<p>x</p>\n"}),
    bid(4): block("mockup", pos="Y", props={"system": "tmt-gui", "layout": "grid", "screens": [{"markup": "<p>x</p>", "label": "Desktop", "preset": "1440", "theme": "dark"}, {"markup": "<p>y</p>", "preset": "custom", "width": 390, "theme": "both"}, *[{"markup": "<p>z</p>"}] * 6]}),
    bid(3): block("page-view", pos="X", props={"label": "Pages", "rows": [{"id": "p1", "name": "One", "stage": "done", "subpages": {"done": 1, "total": 2}}], "filters": [{"field": "project", "value": "p"}], "columns": ["name"], "sort": "title", "limit": 200, "groupBy": "none", "state": "empty", "density": "comfortable", "selected": "p1", "selectable": True}),
})

# ---- invalid -----------------------------------------------------------------------------------
bad("the value is not an object", [])
bad("a key that is not a generated id", {"not-an-id": para()})
bad("a block that is not an object", {bid(1): "paragraph"})
bad("a field outside the closed set", {bid(1): para(extra=1)})
bad("a missing field", {bid(1): {"type": "paragraph", "parent": "root", "pos": "V", "text": rich("")}})
bad("an unknown type", {bid(1): block("banner")})
bad("a divider with text", {bid(1): block("divider", text=rich("not a divider"))})
bad("a quote without text", {bid(1): block("quote")})
bad("a row at the top level", {bid(1): block("row", cells={})})
bad("a block that is its own parent", {bid(1): para(parent=bid(1))})
bad("a parent that is not on the page", {bid(1): para(parent=bid(2))})
bad("a paragraph inside a paragraph", {bid(1): para(), bid(2): para(parent=bid(1), pos="W")})
bad("a card inside a card", {bid(1): block("card"), bid(2): block("card", parent=bid(1), pos="W")})
bad("a topic inside a topic", {bid(1): block("topic", text=rich("a")), bid(2): block("topic", parent=bid(1), text=rich("b"))})
bad("a topic inside a card", {bid(1): block("card"), bid(2): block("topic", parent=bid(1), text=rich("b"))})
bad("a row inside a topic", {bid(1): block("topic", text=rich("a")), bid(2): block("row", parent=bid(1), cells={})})
bad("a topic without a title text", {bid(1): block("topic")})
bad("a topic code that is not from its id", {bid(1): block("topic", props={"code": "T-ABCD"}, text=rich("a"))})
bad("a topic code that a heading has", {
    bid(1): block("topic", props={"code": "T-1000"}, text=rich("a")),
    bid(2): block("heading", pos="W", props={"topic": True, "code": "T-1000"}, text=rich("b")),
})
bad("a topic owner without a name", {bid(1): block("topic", props={"owner": {"id": bid(700)}}, text=rich("a"))})
bad("a topic owner that is not an id", {bid(1): block("topic", props={"owner": {"id": "ben", "name": "Ben"}}, text=rich("a"))})
bad("an archive without a time", {bid(1): block("topic", props={"archived": {"by": "Ben"}}, text=rich("a"))})
bad("an archive at a time that is a float", {bid(1): block("topic", props={"archived": {"at": 1.5, "by": "Ben"}}, text=rich("a"))})
bad("an archive that is a boolean", {bid(1): block("topic", props={"archived": True}, text=rich("a"))})
bad("a block in an archived topic", {
    bid(1): block("topic", props={"archived": {"at": 1, "by": "Ben"}}, text=rich("Launch")),
    bid(2): para(parent=bid(1)),
})
bad("a row inside a card", {bid(1): block("card"), bid(2): block("row", parent=bid(1), cells={})})
for index, pos in enumerate(["", "a0", "a-b", "a b", "é", "1" * 65]):
    bad(f"a position that is not a sort key ({index})", {bid(1): para(pos=pos)})
bad("a position that is not a string", {bid(1): para(pos=5)})
bad("props that are not an object", {bid(1): {**para(""), "props": []}})
bad("a prop outside the type's schema", {bid(1): para(props={"colour": "red"})})
bad("a prop of another type's schema", {bid(1): para(props={"level": 2})})
bad("an enum prop outside its values", {bid(1): block("callout", props={"tone": "info"}, text=rich(""))})
bad("an integer prop out of range", {bid(1): block("heading", props={"level": 4}, text=rich(""))})
bad("a topic heading at level 3", {bid(1): block("heading", props={"level": 3, "topic": True}, text=rich("t"))})
bad("a topic that is not a boolean", {bid(1): block("heading", props={"topic": "yes"}, text=rich("t"))})
bad("a heading progress outside done and off", {bid(1): block("heading", props={"progress": "auto"}, text=rich(""))})
bad("an integer prop that is a float", {bid(1): block("heading", props={"level": 2.5}, text=rich(""))})
bad("an indent of three", {bid(1): block("list", props={"indent": 3}, text=rich(""))})
bad("a boolean prop that is a string", {bid(1): block("todo", props={"checked": "yes"}, text=rich(""))})
bad("a date that is not a date", {bid(1): block("todo", props={"due": "2026-13-01"}, text=rich(""))})
bad("a to-do thread that is not an ID", {bid(1): block("todo", props={"thread": "thread-1"}, text=rich(""))})
bad("a text prop over its limit", {bid(1): block("card", props={"title": "t" * 257})})
bad("a text prop with a control character", {bid(1): block("card", props={"title": "a\nb"})})
bad("a mockup without markup", {bid(1): block("mockup")})
bad("a mockup with both markup and screens", {bid(1): block("mockup", props={"markup": "<p>x</p>", "screens": [{"markup": "<p>y</p>"}]})})
bad("a mockup with no screens", {bid(1): block("mockup", props={"screens": []})})
bad("a mockup with nine screens", {bid(1): block("mockup", props={"screens": [{"markup": "<p>x</p>"}] * 9})})
bad("a mockup screen without markup", {bid(1): block("mockup", props={"screens": [{"label": "Phone"}]})})
bad("a mockup screen with a key outside its set", {bid(1): block("mockup", props={"screens": [{"markup": "<p>x</p>", "height": 844}]})})
bad("a mockup screen that is not an object", {bid(1): block("mockup", props={"screens": ["<p>x</p>"]})})
bad("a mockup screen label over its limit", {bid(1): block("mockup", props={"screens": [{"markup": "<p>x</p>", "label": "l" * 65}]})})
bad("a mockup screen theme outside its values", {bid(1): block("mockup", props={"screens": [{"markup": "<p>x</p>", "theme": "viewer"}]})})
bad("a mockup screen width out of range", {bid(1): block("mockup", props={"screens": [{"markup": "<p>x</p>", "width": 4001}]})})
bad("a mockup screen markup over its size", {bid(1): block("mockup", props={"screens": [{"markup": "x" * (64 * 1024 + 1)}]})})
bad("a mockup layout outside its values", {bid(1): block("mockup", props={"markup": "<p>x</p>", "layout": "stack"})})

# A question asked again in place (#7452): the round now and each earlier round as it was asked.
def asked(n, **extra):
    return {"round": n, "title": "Which layout?", "kind": "single", **extra}
QUESTION = {"kind": "single", "choices": ["List", "Grid"], "description": "Both pass review."}
ok("a question asked again keeps its earlier rounds", {
    bid(1): block("question", props={**QUESTION, "round": 2, "rounds": [asked(1, choices=["List"], other=True, description="Only one.")]}, text=rich("Which layout?")),
    bid(2): block("question", pos="W", props={**QUESTION, "round": 10, "rounds": [asked(n) for n in range(1, 10)]}, text=rich("Which layout?")),
})
bad("a question's round without its earlier rounds", {bid(1): block("question", props={**QUESTION, "round": 2}, text=rich("Q"))})
bad("a question's earlier rounds without its round", {bid(1): block("question", props={**QUESTION, "rounds": [asked(1)]}, text=rich("Q"))})
bad("a question's earlier rounds out of order", {bid(1): block("question", props={**QUESTION, "round": 3, "rounds": [asked(2), asked(1)]}, text=rich("Q"))})
bad("a question asked more than ten rounds", {bid(1): block("question", props={**QUESTION, "round": 11, "rounds": [asked(n) for n in range(1, 11)]}, text=rich("Q"))})
bad("a question's first round numbered as a later one", {bid(1): block("question", props={**QUESTION, "round": 1}, text=rich("Q"))})
bad("an earlier round with a blank title", {bid(1): block("question", props={**QUESTION, "round": 2, "rounds": [{"round": 1, "title": " ", "kind": "single"}]}, text=rich("Q"))})
bad("an earlier round with an unknown key", {bid(1): block("question", props={**QUESTION, "round": 2, "rounds": [asked(1, agent="x")]}, text=rich("Q"))})
bad("a work card without a page", {bid(1): block("work-bundle")})
bad("a work card page that is not an id", {bid(1): block("work-bundle", props={"page": "nope"})})
bad("a ticket outside github", {bid(1): block("work-bundle", props={"page": bid(5), "tickets": [{"label": "x", "href": "https://example.com/1"}]})})
bad("too many tickets", {bid(1): block("work-bundle", props={"page": bid(5), "tickets": [{"label": "x", "href": "https://github.com/a/b"}] * 21})})
bad("too many choices", {bid(1): block("question", props={"choices": ["a"] * 21}, text=rich(""))})
bad("an empty choice", {bid(1): block("question", props={"choices": [""]}, text=rich(""))})
bad("a question description over its size", {bid(1): block("question", props={"description": "d" * 2001}, text=rich(""))})
bad("a tab in a question description", {bid(1): block("question", props={"description": "a\tb"}, text=rich(""))})
bad("a question description that is not text", {bid(1): block("question", props={"description": 1}, text=rich(""))})
bad("duplicate column ids", {bid(1): block("table", props={"columns": [{"id": "a", "name": "A"}, {"id": "a", "name": "B"}]})})
bad("a column id outside its grammar", {bid(1): block("table", props={"columns": [{"id": "a b", "name": "A"}]})})
bad("a column without a name", {bid(1): block("table", props={"columns": [{"id": "a", "name": ""}]})})
bad("a column width outside its values", {bid(1): block("table", props={"columns": [{"id": "a", "name": "A", "width": "wide"}]})})
bad("too many columns", {bid(1): block("table", props={"columns": [{"id": f"c{i}", "name": "n"} for i in range(33)]})})
bad("an image without a source", {bid(1): block("image", props={"images": [{"alt": "a"}]})})
bad("an image source of javascript:", {bid(1): block("image", props={"images": [{"src": "javascript:alert(1)"}]})})
bad("an image source of data:", {bid(1): block("image", props={"images": [{"src": "data:image/png;base64,AAAA"}]})})
bad("an image source of plain http", {bid(1): block("image", props={"images": [{"src": "http://example.com/a.png"}]})})
bad("an image source that is relative", {bid(1): block("image", props={"images": [{"src": "/a.png"}]})})
bad("an image source that is a bare name", {bid(1): block("image", props={"images": [{"src": "a.png"}]})})
bad("an image source with a space", {bid(1): block("image", props={"images": [{"src": "https://example.com/a b.png"}]})})
bad("an image source with a trailing line feed", {bid(1): block("image", props={"images": [{"src": "https://example.com/a.png\n"}]})})
bad("an image source with a no-break space", {bid(1): block("image", props={"images": [{"src": "https://example.com/a\u00a0.png"}]})})
bad("an image source with only a scheme", {bid(1): block("image", props={"images": [{"src": "https://"}]})})
bad("an image source of a mailto link", {bid(1): block("image", props={"images": [{"src": "mailto:a@example.com"}]})})
bad("an image source of an uppercase https scheme", {bid(1): block("image", props={"images": [{"src": "HTTPS://example.com/a.png"}]})})
bad("an image source naming an attachment with a malformed token", {bid(1): block("image", props={"images": [{"src": "colab-attachment:ABCDEF01"}]})})
bad("an image source naming an attachment with a short token", {bid(1): block("image", props={"images": [{"src": "colab-attachment:abcdef0"}]})})
bad("an image source naming an attachment with no token", {bid(1): block("image", props={"images": [{"src": "colab-attachment:"}]})})
bad("a file link of javascript:", {bid(1): block("image", props={"variant": "file", "files": [{"name": "n", "href": "javascript:alert(1)"}]})})
bad("a file link of data:", {bid(1): block("image", props={"variant": "file", "files": [{"name": "n", "href": "data:text/html,<p>x</p>"}]})})
bad("a file link that is relative", {bid(1): block("image", props={"variant": "file", "files": [{"name": "n", "href": "/a.pdf"}]})})
bad("a file link that is a bare name", {bid(1): block("image", props={"variant": "file", "files": [{"name": "n", "href": "a.pdf"}]})})
bad("a file link with a space", {bid(1): block("image", props={"variant": "file", "files": [{"name": "n", "href": "https://example.com/a b.pdf"}]})})
bad("a file link with a tab", {bid(1): block("image", props={"variant": "file", "files": [{"name": "n", "href": "https://example.com/a\t.pdf"}]})})
bad("a file link with only a scheme", {bid(1): block("image", props={"variant": "file", "files": [{"name": "n", "href": "mailto:"}]})})
bad("a file link of an ftp scheme", {bid(1): block("image", props={"variant": "file", "files": [{"name": "n", "href": "ftp://example.com/a.pdf"}]})})
bad("a file link naming an attachment with a malformed token", {bid(1): block("image", props={"variant": "file", "files": [{"name": "n", "href": "colab-attachment:xyz"}]})})
bad("a file link that is empty", {bid(1): block("image", props={"variant": "file", "files": [{"name": "n", "href": ""}]})})
bad("a page-view filter on an unknown field", {bid(1): block("page-view", props={"filters": [{"field": "colour", "value": "x"}]})})
bad("a page-view limit of zero", {bid(1): block("page-view", props={"limit": 0})})
ok("charts of every kind with gaps and their edges", {
    bid(1): block("chart", props={"kind": "stacked-bar", "title": "Tokens a week", "categories": ["Mon", "Tue"], "series": [{"name": f"s{i}", "values": [i, None]} for i in range(8)], "max": 9007199254740991}),
    bid(2): block("chart", pos="W", props={"kind": "bar", "title": "t" * 128, "categories": [f"{i}" for i in range(60)], "series": [{"name": "n" * 64, "values": [0] * 60}]}),
    bid(3): block("chart", pos="X", props={"kind": "bar", "title": "t", "categories": ["a"], "series": [{"name": "n", "values": [None]}], "decimals": 3}),
    bid(4): block("chart", pos="Y", props={"kind": "meter", "title": "t", "categories": ["a", "b"], "series": [{"name": "Left", "values": [1, None]}], "max": 2}),
})
CHART = {"kind": "stacked-bar", "title": "t", "categories": ["a", "b"], "series": [{"name": "n", "values": [1, 2]}]}
def chart(**change):
    props = {**CHART, **change}
    return {bid(1): block("chart", props={k: v for k, v in props.items() if v is not ...})}
bad("a chart without a kind", chart(kind=...))
bad("a chart without a title", chart(title=...))
bad("a chart with an empty title", chart(title=""))
bad("a chart without categories", chart(categories=...))
bad("a chart without series", chart(series=...))
bad("a chart of an unknown kind", chart(kind="pie"))
bad("a line chart, not a v1 kind", chart(kind="line"))
bad("an area chart, not a v1 kind", chart(kind="area"))
bad("a chart with no categories", chart(categories=[], series=[{"name": "n", "values": []}]))
bad("a chart with 61 categories", chart(categories=[f"{i}" for i in range(61)], series=[{"name": "n", "values": [0] * 61}]))
bad("a chart category that is empty", chart(categories=["a", ""]))
bad("a chart with no series", chart(series=[]))
bad("a chart with nine series", chart(series=[{"name": f"s{i}", "values": [1, 2]} for i in range(9)]))
bad("a chart series without a name", chart(series=[{"values": [1, 2]}]))
bad("a chart series with an extra key", chart(series=[{"name": "n", "values": [1, 2], "colour": "red"}]))
bad("a chart series shorter than its categories", chart(series=[{"name": "n", "values": [1]}]))
bad("a chart series longer than its categories", chart(series=[{"name": "n", "values": [1, 2, 3]}]))
bad("a chart value below zero", chart(series=[{"name": "n", "values": [1, -1]}]))
bad("a chart value with a fraction", chart(series=[{"name": "n", "values": [1, 1.5]}]))
bad("a chart value as text", chart(series=[{"name": "n", "values": [1, "2"]}]))
bad("a chart value past the exact range", chart(series=[{"name": "n", "values": [1, 9007199254740992]}]))
bad("a bar chart of two series", chart(kind="bar", series=[{"name": "a", "values": [1, 2]}, {"name": "b", "values": [1, 2]}]))
bad("a meter of two series", chart(kind="meter", series=[{"name": "a", "values": [1, 2]}, {"name": "b", "values": [1, 2]}]))
bad("a chart max of zero", chart(max=0))
bad("a chart with four decimal places", chart(decimals=4))
bad("a chart with decimals as text", chart(decimals="1"))
bad("a chart with text", {bid(1): block("chart", props=CHART, text=rich("x"))})
# A diagram's text is its Mermaid source (#6746): plain, any text the page may hold; the page draws
# only the kinds it admits, so typing through a half-written source is never refused.
ok("diagrams with a title at its edge, any source and none", {
    bid(1): block("diagram", props={"title": "t" * 128}, text=rich("flowchart TD\n  A{Ok?} -->|yes| B")),
    bid(2): block("diagram", pos="W", text=rich("sequenceDiagram\n  A->>B: hi")),
    bid(3): block("diagram", pos="X", text=rich("")),
})
bad("a diagram without text", {bid(1): block("diagram")})
bad("marks on a diagram", {bid(1): block("diagram", text=rich("abc", [{"from": 0, "to": 1, "mark": "bold"}]))})
bad("a diagram title over 128 bytes", {bid(1): block("diagram", props={"title": "t" * 129}, text=rich("graph TD"))})
bad("a diagram title over one line", {bid(1): block("diagram", props={"title": "a\nb"}, text=rich("graph TD"))})
bad("a diagram with an unknown prop", {bid(1): block("diagram", props={"theme": "dark"}, text=rich("graph TD"))})
bad("props over the type's size", {bid(1): block("page-view", props={"rows": [{"id": f"p{i}", "name": "n" * 200} for i in range(200)]})})
bad("a text block without text", {bid(1): {"type": "paragraph", "parent": "root", "pos": "V", "props": {}}})
bad("text on a block that has none", {bid(1): block("table", text=rich(""))})
bad("text that is a bare string", {bid(1): block("paragraph", text="hello")})
bad("text with an extra key", {bid(1): block("paragraph", text={"s": "a", "marks": [], "x": 1})})
bad("text over 64 KiB", {bid(1): block("paragraph", text=rich("a" * (64 * 1024 + 1)))})
bad("text with a control character", {bid(1): block("paragraph", text=rich("bell\x07"))})
bad("marks on a code block", {bid(1): block("code", text=rich("abc", [{"from": 0, "to": 1, "mark": "bold"}]))})
bad("marks on a question", {bid(1): block("question", text=rich("abc", [{"from": 0, "to": 1, "mark": "bold"}]))})
bad("a mark with an empty range", {bid(1): block("paragraph", text=rich("abc", [{"from": 1, "to": 1, "mark": "bold"}]))})
bad("a mark past the end", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 4, "mark": "bold"}]))})
bad("a mark counted in UTF-16 units", {bid(1): block("paragraph", text=rich("🐈", [{"from": 0, "to": 2, "mark": "bold"}]))})
bad("an unknown mark", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "overline"}]))})
bad("a colour that is a hex value", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "color", "value": "#ff0000"}]))})
bad("a colour that carries CSS", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "color", "value": "red;background:url(x)"}]))})
bad("a colour outside the palette", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "color", "value": "teal"}]))})
bad("an upper-case palette name", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "highlight", "value": "Yellow"}]))})
bad("a highlight without a value", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "highlight"}]))})
bad("a strike with a value", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "strike", "value": "x"}]))})
bad("a flag mark with a value", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "bold", "value": "x"}]))})
bad("a link without a value", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "link"}]))})
bad("a link that is a script", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "link", "value": "javascript:alert(1)"}]))})
bad("a link that is data", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "link", "value": "data:text/html,<script>alert(1)</script>"}]))})
bad("a link with an upper-case script scheme", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "link", "value": "JAVASCRIPT:alert(1)"}]))})
bad("a link with a file scheme", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "link", "value": "file:///etc/passwd"}]))})
bad("a link with a space", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "link", "value": "https://a b/"}]))})
bad("an agent mark with a space", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "agent", "value": "a b"}]))})
bad("a block mark that is not an id", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "block", "value": "x"}]))})
bad("a block mark with an empty page", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "block", "value": "/" + bid(9)}]))})
bad("a block mark with an empty block", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "block", "value": bid(8) + "/"}]))})
bad("a block mark whose page is not an id", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "block", "value": "x/" + bid(9)}]))})
bad("a block mark with three parts", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "block", "value": bid(7) + "/" + bid(8) + "/" + bid(9)}]))})
bad("a block mark with an upper-case page", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "block", "value": "ABCDEF00-0000-4000-8000-000000000008/" + bid(9)}]))})
bad("overlapping runs of one mark", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 2, "mark": "bold"}, {"from": 1, "to": 3, "mark": "bold"}]))})
bad("adjacent runs of one mark and value that are not merged", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "bold"}, {"from": 1, "to": 2, "mark": "bold"}]))})
bad("marks out of order", {bid(1): block("paragraph", text=rich("abc", [{"from": 1, "to": 2, "mark": "bold"}, {"from": 0, "to": 1, "mark": "italic"}]))})
bad("marks tied on range out of mark order", {bid(1): block("paragraph", text=rich("abc", [{"from": 0, "to": 1, "mark": "italic"}, {"from": 0, "to": 1, "mark": "bold"}]))})
bad("a row with props", {bid(1): block("table"), bid(2): block("row", parent=bid(1), props={"a": 1}, cells={})})
bad("a row with text", {bid(1): block("table"), bid(2): block("row", parent=bid(1), cells={}, text=rich(""))})
bad("a row without cells", {bid(1): block("table"), bid(2): block("row", parent=bid(1))})
bad("cells on a paragraph", {bid(1): para(cells={})})
bad("a cell that is a bare string", {bid(1): block("table"), bid(2): block("row", parent=bid(1), cells={"a": "x"})})
bad("a cell column id outside its grammar", {bid(1): block("table"), bid(2): block("row", parent=bid(1), cells={"a b": rich("x")})})
bad("a cell over 4 KiB", {bid(1): block("table"), bid(2): block("row", parent=bid(1), cells={"a": rich("a" * 4097)})})
bad("a row with too many cells", {bid(1): block("table"), bid(2): block("row", parent=bid(1), cells={f"c{i}": rich("") for i in range(65)})})
bad("a deleted time that is negative", {bid(1): para(deleted=-1)})
bad("a deleted time that is a float", {bid(1): para(deleted=1.5)})
bad("a deleted time that is a string", {bid(1): para(deleted="now")})
bad("a deleted time past the exact range", {bid(1): para(deleted=9007199254740992)})
bad("a deleted flag that is a boolean", {bid(1): para(deleted=True)})
bad("more blocks than a page holds", {bid(i): para("", pos="V") for i in range(1, 2050)})
bad("a table with too many rows", {bid(1): block("table"), **{bid(i + 2): block("row", parent=bid(1), cells={}) for i in range(513)}})

# ---- autolink ----------------------------------------------------------------------------------
# Which bare URLs in rich text become `link` marks when a writer asks for it (#7202): the browser on
# a space, an Enter or a paste, and the CLI on its writes. An independent model of the rule, checked
# against the hand-written expectation of every case.
CLOSERS = {")": "(", "]": "["}
TRAILING = set(".,;:!?'\"*>")
OPENERS = set("([<\"'")


def autolink_model(s, marks=()):
    chars = list(s)
    covered = set()
    for m in marks:
        if m["mark"] in ("link", "code"):
            covered.update(range(m["from"], m["to"]))
    out = []
    at = 0
    while at < len(chars):
        if chars[at].isspace() or ord(chars[at]) < 0x20 or 0x7F <= ord(chars[at]) < 0xA0:
            at += 1
            continue
        end = at
        while end < len(chars) and not (chars[end].isspace() or ord(chars[end]) < 0x20 or 0x7F <= ord(chars[end]) < 0xA0):
            end += 1
        start = at
        while start < end and chars[start] in OPENERS:
            start += 1
        token = "".join(chars[start:end])
        scheme = next((p for p in ("https://", "http://") if token.startswith(p)), None)
        if scheme:
            stop = end
            while stop > start:
                last = chars[stop - 1]
                url = "".join(chars[start:stop])
                if last in TRAILING or (last in CLOSERS and url.count(CLOSERS[last]) < url.count(last)):
                    stop -= 1
                else:
                    break
            url = "".join(chars[start:stop])
            if len(url) > len(scheme) and len(url.encode()) <= 2048 and not covered & set(range(start, stop)):
                out.append({"from": start, "to": stop, "value": url})
        at = end
    return out


autolink = []


def link_case(name, s, links, marks=None):
    case = {"name": name, "text": s, "links": links}
    if marks:
        case["marks"] = marks
    assert autolink_model(s, marks or ()) == links, (name, autolink_model(s, marks or ()))
    autolink.append(case)


link_case("a URL between words", "see https://example.com/a for details", [{"from": 4, "to": 25, "value": "https://example.com/a"}])
link_case("an http URL", "http://example.com", [{"from": 0, "to": 18, "value": "http://example.com"}])
link_case("a sentence's full stop stays out", "Read https://example.com.", [{"from": 5, "to": 24, "value": "https://example.com"}])
link_case("a trailing comma and query stay right", "go to https://a.example/p?q=1&r=2, then", [{"from": 6, "to": 33, "value": "https://a.example/p?q=1&r=2"}])
link_case("parentheses around a URL stay out", "(https://example.com/x)", [{"from": 1, "to": 22, "value": "https://example.com/x"}])
link_case("balanced parentheses in a URL stay in", "https://en.wikipedia.org/wiki/Foo_(bar)", [{"from": 0, "to": 39, "value": "https://en.wikipedia.org/wiki/Foo_(bar)"}])
link_case("quotes around a URL stay out", "\"https://q.example\"", [{"from": 1, "to": 18, "value": "https://q.example"}])
link_case("two URLs", "http://a.example and https://b.example", [{"from": 0, "to": 16, "value": "http://a.example"}, {"from": 21, "to": 38, "value": "https://b.example"}])
link_case("a URL after a line break and before a tab", "line\nhttps://n.example\tend", [{"from": 5, "to": 22, "value": "https://n.example"}])
link_case("offsets count scalar values", "🐈 https://x.example", [{"from": 2, "to": 19, "value": "https://x.example"}])
link_case("a script URL is not a link", "javascript:alert(1) https://ok.example", [{"from": 20, "to": 38, "value": "https://ok.example"}])
link_case("mailto is not autolinked", "write to mailto:a@b.example", [])
link_case("a scheme with nothing after it", "https:// is a prefix", [])
link_case("an upper-case scheme", "HTTPS://X.EXAMPLE", [])
link_case("a scheme inside a word", "see:https://x.example", [])
link_case("a URL over the mark's 2048 bytes", "https://" + "a" * 2041, [])
link_case("a URL at the mark's 2048 bytes", "https://" + "a" * 2040, [{"from": 0, "to": 2048, "value": "https://" + "a" * 2040}])
link_case("text already linked stays as it is", "docs https://x.example", [], marks=[{"from": 5, "to": 22, "mark": "link", "value": "https://y.example"}])
link_case("code stays code", "run https://x.example", [], marks=[{"from": 4, "to": 21, "mark": "code"}])
link_case("a table cell's two lines, as a browser cell commit or the CLI writes them", "Docs\nhttps://cell.example/a)", [{"from": 5, "to": 27, "value": "https://cell.example/a"}])
link_case("bold text is linked too", "https://x.example", [{"from": 0, "to": 17, "value": "https://x.example"}], marks=[{"from": 0, "to": 17, "mark": "bold"}])

# ---- markdown ----------------------------------------------------------------------------------
# Inline Markdown a writer turns into marks when it asks for it (#7218): the serve on an op with
# `markdown: true` (the CLI sets it), and the browser on typed and pasted text. An independent model
# of the rule, checked against the hand-written expectation of every case.
MARK_ORDER = ["bold", "italic", "code", "strike", "underline", "link", "agent", "block", "color", "highlight"]
PALETTE = ["grey", "brown", "orange", "yellow", "green", "blue", "purple", "pink", "red"]
ESCAPABLE = set("\\*_`~[]{}()>-")
LINK_SCHEMES = ("https://", "http://", "mailto:")


def safe_link(url):
    return (len(url.encode()) <= 2048 and any(len(url) > len(p) and url.startswith(p) for p in LINK_SCHEMES)
            and not any(c.isspace() or ord(c) < 0x20 or 0x7F <= ord(c) < 0xA0 for c in url))


def md_run(chars, at, end):
    n = 0
    while at + n < end and chars[at + n] == chars[at]:
        n += 1
    return n


def md_code_close(chars, at, end):
    if md_run(chars, at, end) != 1:
        return None
    j = at + 1
    while j < end:
        if chars[j] == "`":
            n = md_run(chars, j, end)
            if n == 1 and j > at + 1:
                return j
            j += n
        else:
            j += 1
    return None


def md_skip(chars, at, end):
    if chars[at] == "\\" and at + 1 < end and chars[at + 1] in ESCAPABLE:
        return at + 2
    if chars[at] == "`":
        close = md_code_close(chars, at, end)
        return None if close is None else close + 1
    return None


def md_word(chars, at):
    return 0 <= at < len(chars) and chars[at].isalnum()


def md_parse(chars, at, end):
    """Nodes as (extent_from, extent_to, removed ranges, marks [(from, to, mark, value)], children)."""
    nodes = []
    while at < end:
        c = chars[at]
        if c == "\\" and at + 1 < end and chars[at + 1] in ESCAPABLE:
            nodes.append((at, at + 2, [(at, at + 1)], [], []))
            at += 2
            continue
        if c == "`":
            close = md_code_close(chars, at, end)
            if close is None:
                at += md_run(chars, at, end)
            else:
                nodes.append((at, close + 1, [(at, at + 1), (close, close + 1)], [(at + 1, close, "code", None)], []))
                at = close + 1
            continue
        if c == "[":
            found = None
            j = at + 1
            while j < end:
                nxt = md_skip(chars, j, end)
                if nxt is not None:
                    j = nxt
                    continue
                if chars[j] == "[":
                    break
                if chars[j] == "]":
                    if j > at + 1:
                        found = j
                    break
                j += 1
            tail = None
            if found is not None and found + 1 < end and chars[found + 1] == "(":
                depth, k = 0, found + 2
                while k < end:
                    if chars[k] == "(":
                        depth += 1
                    elif chars[k] == ")" and depth == 0:
                        url = "".join(chars[found + 2:k])
                        if safe_link(url):
                            tail = (k, [("link", url)])
                        break
                    elif chars[k] == ")":
                        depth -= 1
                    elif chars[k].isspace() or ord(chars[k]) < 0x20:
                        break
                    k += 1
            elif found is not None and found + 1 < end and chars[found + 1] == "{":
                close = next((k for k in range(found + 2, end) if chars[k] == "}"), None)
                if close is not None:
                    marks, okay = [], True
                    for cls in [x for x in "".join(chars[found + 2:close]).split(" ") if x]:
                        if cls == ".underline":
                            m = ("underline", None)
                        elif cls.startswith(".color-") and cls[7:] in PALETTE:
                            m = ("color", cls[7:])
                        elif cls.startswith(".highlight-") and cls[11:] in PALETTE:
                            m = ("highlight", cls[11:])
                        else:
                            okay = False
                            break
                        if any(seen == m[0] for seen, _ in marks):
                            okay = False
                            break
                        marks.append(m)
                    if okay and marks:
                        tail = (close, marks)
            if tail is None:
                at += 1
                continue
            close, marks = tail
            nodes.append((at, close + 1, [(at, at + 1), (found, close + 1)],
                          [(at + 1, found, m, v) for m, v in marks], md_parse(chars, at + 1, found)))
            at = close + 1
            continue
        if c in "*_~":
            n = md_run(chars, at, end)
            mark = {("*", 1): "italic", ("_", 1): "italic", ("*", 2): "bold", ("~", 2): "strike"}.get((c, n))
            opens = at + n < end and not chars[at + n].isspace() and (c != "_" or not md_word(chars, at - 1))
            close = None
            if mark and opens:
                j = at + n
                while j < end:
                    nxt = md_skip(chars, j, end)
                    if nxt is not None:
                        j = nxt
                        continue
                    if chars[j] != c:
                        j += 1
                        continue
                    m = md_run(chars, j, end)
                    if m == n and j > at + n and not chars[j - 1].isspace() and (c != "_" or not md_word(chars, j + m)):
                        close = j
                        break
                    j += m
            if close is None:
                at += n
                continue
            nodes.append((at, close + n, [(at, at + n), (close, close + n)], [(at + n, close, mark, None)],
                          md_parse(chars, at + n, close)))
            at = close + n
            continue
        at += 1
    return nodes


def canonical_rich(chars, attrs):
    runs = []
    for mark in MARK_ORDER:
        start = 0
        while start < len(attrs):
            value = attrs[start].get(mark)
            end = start + 1
            while end < len(attrs) and attrs[end].get(mark) == value:
                end += 1
            if value is not None:
                runs.append((start, end, MARK_ORDER.index(mark), value))
            start = end
    runs.sort(key=lambda r: (r[0], r[1], r[2]))
    marks = []
    for start, end, index, value in runs:
        mark = {"from": start, "to": end, "mark": MARK_ORDER[index]}
        if value is not True:
            mark["value"] = value
        marks.append(mark)
    return {"s": "".join(chars), "marks": marks}


def markdown_model(s, marks=(), written=None):
    chars = list(s)
    written = written if written is not None else [(0, len(chars))]
    attrs = [dict() for _ in chars]
    for m in marks:
        for i in range(m["from"], m["to"]):
            attrs[i][m["mark"]] = m.get("value", True)
    nodes, start = [], 0
    for at in range(len(chars) + 1):
        if at == len(chars) or chars[at] == "\n":
            nodes += md_parse(chars, start, at)
            start = at + 1
    removed, added = set(), []

    def emit(node):
        _, _, cut, ms, children = node
        for a, b in cut:
            removed.update(range(a, b))
        added.extend(ms)
        for child in children:
            emit(child)

    for node in nodes:
        a, b = node[0], node[1]
        touched = any(x < y and a < y and b > x for x, y in written)
        if touched and not any("code" in attrs[i] for i in range(a, b)):
            emit(node)
    for a, b, mark, value in added:
        for i in range(a, b):
            if i not in removed:
                attrs[i][mark] = True if value is None else value
    kept = [i for i in range(len(chars)) if i not in removed]
    return canonical_rich([chars[i] for i in kept], [attrs[i] for i in kept])


markdown = []


def md_case(name, s, expect_s, expect_marks, marks=None, written=None):
    case = {"name": name, "text": s}
    if marks:
        case["marks"] = marks
    if written is not None:
        case["written"] = [list(span) for span in written]
    case["expect"] = {"s": expect_s, "marks": expect_marks}
    got = markdown_model(s, marks or (), written)
    assert got == case["expect"], (name, got)
    markdown.append(case)


def m(a, b, mark, value=None):
    out = {"from": a, "to": b, "mark": mark}
    if value is not None:
        out["value"] = value
    return out


md_case("bold", "a **b** c", "a b c", [m(2, 3, "bold")])
md_case("italic with asterisks", "an *it* word", "an it word", [m(3, 5, "italic")])
md_case("italic with underscores", "an _it_ word", "an it word", [m(3, 5, "italic")])
md_case("strike", "~~old~~ new", "old new", [m(0, 3, "strike")])
md_case("code", "run `tmt colab serve` now", "run tmt colab serve now", [m(4, 19, "code")])
md_case("code content stays literal", "`a **b** c`", "a **b** c", [m(0, 9, "code")])
md_case("a link", "see [docs](https://example.com/d) now", "see docs now", [m(4, 8, "link", "https://example.com/d")])
md_case("a link with balanced parentheses", "[w](https://en.wikipedia.org/wiki/Foo_(bar))", "w", [m(0, 1, "link", "https://en.wikipedia.org/wiki/Foo_(bar)")])
md_case("a mailto link", "[mail](mailto:a@b.example)", "mail", [m(0, 4, "link", "mailto:a@b.example")])
md_case("a script link stays literal", "[x](javascript:alert(1))", "[x](javascript:alert(1))", [])
md_case("a relative link stays literal", "[x](/docs)", "[x](/docs)", [])
md_case("a link with a space stays literal", "[x](https://a.example/a b)", "[x](https://a.example/a b)", [])
md_case("an underline span", "[new]{.underline} settings", "new settings", [m(0, 3, "underline")])
md_case("a colour span", "[offline]{.color-red} agents", "offline agents", [m(0, 7, "color", "red")])
md_case("a highlight span", "[update first]{.highlight-yellow}", "update first", [m(0, 12, "highlight", "yellow")])
md_case("one span with three classes", "[x]{.underline .color-blue .highlight-pink}", "x", [m(0, 1, "underline"), m(0, 1, "color", "blue"), m(0, 1, "highlight", "pink")])
md_case("a colour outside the palette stays literal", "[x]{.color-teal}", "[x]{.color-teal}", [])
md_case("two colours in one span stay literal", "[x]{.color-red .color-blue}", "[x]{.color-red .color-blue}", [])
md_case("a class without its dot stays literal", "[x]{underline}", "[x]{underline}", [])
md_case("bold around italic", "**a *b* c**", "a b c", [m(0, 5, "bold"), m(2, 3, "italic")])
md_case("italic around bold", "*a **b** c*", "a b c", [m(0, 5, "italic"), m(2, 3, "bold")])
md_case("bold link text", "[**docs**](https://x.example)", "docs", [m(0, 4, "bold"), m(0, 4, "link", "https://x.example")])
md_case("an underscore inside a word link text", "[my_doc](https://x.example)", "my_doc", [m(0, 6, "link", "https://x.example")])
md_case("snake_case stays literal", "use snake_case_name here", "use snake_case_name here", [])
md_case("__init__ stays literal", "call __init__ first", "call __init__ first", [])
md_case("an opener before a space stays literal", "a * b * c", "a * b * c", [])
md_case("a closer after a space stays literal", "*a *", "*a *", [])
md_case("a run of three stays literal", "***x***", "***x***", [])
md_case("four asterisks stay literal", "****", "****", [])
md_case("one tilde stays literal", "~a~", "~a~", [])
md_case("two backticks stay literal", "``a``", "``a``", [])
md_case("escapes keep their character", "2 \\* 3 \\* 4", "2 * 3 * 4", [])
md_case("escaped paragraph markers stay literal", "\\> quote and \\---", "> quote and ---", [])
md_case("an escaped asterisk inside bold", "**a\\*b**", "a*b", [m(0, 3, "bold")])
md_case("nothing crosses a line feed", "**a\nb**", "**a\nb**", [])
md_case("each line converts on its own", "**a**\n*b*", "a\nb", [m(0, 1, "bold"), m(2, 3, "italic")])
md_case("offsets count scalar values", "🐈 **貓**", "🐈 貓", [m(2, 3, "bold")])
md_case("only what touches a written span converts", "*old* and **new**", "*old* and new", [m(10, 13, "bold")], written=[(10, 17)])
md_case("delimiters written around kept text convert", "very **important**", "very important", [m(5, 14, "bold")], written=[(5, 7), (16, 18)])
md_case("literal text an op did not write stays", "a*b*c and x", "a*b*c and x", [], written=[(10, 11)])
md_case("a typed closer converts", "an *it*", "an it", [m(3, 5, "italic")], written=[(6, 7)])
md_case("code-marked text stays as it is", "run **x**", "run **x**", [m(4, 9, "code")], marks=[m(4, 9, "code")])
md_case("existing marks move with the text", "**a** b", "a b", [m(0, 1, "bold"), m(2, 3, "italic")], marks=[m(6, 7, "italic")])
md_case("a link URL may hold an asterisk", "[a](https://x.example/*)", "a", [m(0, 1, "link", "https://x.example/*")])

doc = {
    "format": "tmt-colab-blocks",
    "version": 1,
    "description": "Hand-authored cases for the closed `blocks` value of a structured page (#6004), written by blocks-reference.py. `valid` values are accepted and `invalid` ones refused, each for the one rule its name states. Shared by the native validator and the browser fold validator; limits are the colab-v1 \"Structured pages\" limits.",
    "valid": valid,
    "invalid": invalid,
    "autolinkDescription": "Bare URLs that become `link` marks when a writer asks for autolinking (#7202): a token of non-space, non-control characters that starts with `https://` or `http://` (lower-case), after any opening `(`, `[`, `<` or quote, with trailing `.,;:!?*>` and quotes, and a `)` or `]` without its opener in the URL, left out. It must hold something after the scheme, pass the link mark's 2048-byte rule, and not overlap a `link` or `code` mark. `mailto:` is not autolinked. Offsets count scalar values. `links` are the marks the writer adds.",
    "autolink": autolink,
    "markdownDescription": "Inline Markdown that becomes marks when a writer asks for it (#7218): `**bold**`, `*italic*`, `_italic_`, `~~strike~~`, `` `code` `` (literal content), `[text](url)` when the URL passes the link rule, and the Pandoc span `[text]{.underline .color-<name> .highlight-<name>}` (palette names, each kind once). A delimiter run counts only at its exact length (1 for `*`, `_` and a backtick, 2 for `**` and `~~`) and a closer matches its opener's run; an opener is followed by a non-space and a closer is preceded by one; `_` never opens or closes inside a word; nothing crosses a line feed; a backslash before one of ``\\ * _ ` ~ [ ] { } ( ) > -`` keeps it literal. Only a construct with a character in a `written` span (default: the whole text) converts, and none under a `code` mark. Offsets count scalar values. `expect` is the canonical text after the conversion.",
    "markdown": markdown,
}
text = json.dumps(doc, ensure_ascii=False, indent=2) + "\n"

# The page around the blocks: which metadata a page of blocks may carry (the decoder's projection
# rules). Each case is a content document with `html` (empty unless the case gives one: a converted
# page keeps its old source there, frozen), no `blocks` root yet and `title` plus the `meta` below;
# `valid` says whether the decoder and the fold accept it.
CONVERTED_AT = 1_794_000_000_000  # ms
blocks_meta = lambda **extra: {"pageType": "blocks", **extra}
pages = []
LEGACY = "<h1>Old page</h1>\n<p>Kept exactly as it was.</p>\n"
def page(name, meta, ok, html=None, blocks_root=None):
    case = {"name": name}
    if html is not None:
        case["html"] = html
    if blocks_root is not None:
        case["blocksRoot"] = blocks_root
    pages.append({**case, "meta": meta, "valid": ok})
page("an ordinary page", {}, True)
page("a new page of blocks, with no legacy source and no conversion time", blocks_meta(), True)
page("a page of blocks with work", blocks_meta(work={"version": 2, "order": []}), True)
resource_key = "url:" + "0" * 64
resource_state = {"version": 1, "entries": {resource_key: {"title": "Review", "pinned": True, "removed": True}}}
page("an ordinary page keeps resource overrides", {"resources": resource_state}, True)
page("a page of blocks keeps resource overrides", blocks_meta(resources=resource_state), True)
resource_agent = {"id": "50000000-0000-1000-8000-000000000001", "name": "Agent"}
resource_agent_title = {"value": "Build report", "agent": resource_agent}
resource_agent_status = {"value": "ci-running", "agent": resource_agent}
page("resource agent metadata keeps independent provenance",
     blocks_meta(resources={"version": 1, "entries": {resource_key: {
         "agentTitle": resource_agent_title, "status": resource_agent_status, "removed": True}}}), True)

page("a dashboard cannot carry resources",
     {"pageType": "shell", "shell": {"version": 1, "items": {}, "order": []}, "resources": resource_state},
     False)
for name, value in [
    ("unsupported resource version", {**resource_state, "version": 2}),
    ("empty resource map", {"version": 1, "entries": {}}),
    ("raw resource URL", {"version": 1, "entries": {"https://example.com": {"removed": True}}}),
    ("empty resource override", {"version": 1, "entries": {resource_key: {}}}),
    ("false resource flag", {"version": 1, "entries": {resource_key: {"pinned": False}}}),
    ("resource title over its byte limit", {"version": 1, "entries": {resource_key: {"title": "é" * 65}}}),
    ("unknown resource field", {"version": 1, "entries": {resource_key: {"removed": True, "extra": 1}}}),
    ("unknown resource status", {"version": 1, "entries": {resource_key: {
        "status": {**resource_agent_status, "value": "not-a-status"}}}}),
    ("resource agent title without an identity", {"version": 1, "entries": {resource_key: {
        "agentTitle": {**resource_agent_title, "agent": {"name": "Agent"}}}}}),
]:
    page(name, blocks_meta(resources=value), False)

page("a page of blocks with attachments", blocks_meta(attachments=[]), True)
page("a page of blocks made from a template", blocks_meta(fromTemplate={"name": "report"}), True)
page("a page of blocks with a state", blocks_meta(pageState="done"), True)
page("a page of blocks converted in place from an empty page: convertedAt, no legacy source", blocks_meta(convertedAt=CONVERTED_AT), True)
page("a page of blocks converted at time zero", blocks_meta(convertedAt=0), True)
topic_of = {"page": "50000000-0000-4000-8000-000000000001", "code": "T-8F4A"}
page("the page of an archived topic", blocks_meta(topicOf=topic_of), True)
page("an ordinary page that says it was a topic", {"topicOf": topic_of}, False)
page("a page of an archived topic without its code", blocks_meta(topicOf={"page": topic_of["page"]}), False)
page("a page of an archived topic with a code of another form", blocks_meta(topicOf={**topic_of, "code": "8F4A"}), False)
page("a page of an archived topic of no page", blocks_meta(topicOf={**topic_of, "page": "root"}), False)
board_of = {"page": "50000000-0000-4000-8000-000000000001", "conversation": "chat"}
page("the page of a kept whiteboard of a Chat", blocks_meta(board=board_of), True)
page("the page of a kept whiteboard of a thread", blocks_meta(board={**board_of, "conversation": "50000000-0000-4000-8000-000000000002"}), True)
page("the page of a kept whiteboard with a block", blocks_meta(board=board_of), False, blocks_root="live")
page("an ordinary page that keeps a whiteboard", {"board": board_of}, False)
page("the page of a kept whiteboard of no page", blocks_meta(board={**board_of, "page": "root"}), False)
page("the page of a kept whiteboard of no conversation", blocks_meta(board={"page": board_of["page"]}), False)
page("the page of a kept whiteboard of a conversation with another name", blocks_meta(board={**board_of, "conversation": "Chat"}), False)
page("the page of a kept whiteboard that was a topic", blocks_meta(board=board_of, topicOf=topic_of), False)
page("the page of a kept whiteboard with files", blocks_meta(board=board_of, attachments=[]), False)
page("a page of blocks holding the legacy source of a converted page", blocks_meta(), True, html=LEGACY)
page(
    "a page of blocks with a legacy source, work, a state, attachments and fromTemplate",
    blocks_meta(work={"version": 2, "order": []}, pageState="done", attachments=[], fromTemplate={"name": "report"}),
    True,
    html=LEGACY,
)
page("a page of blocks converted in place: convertedAt beside its legacy source", blocks_meta(convertedAt=CONVERTED_AT), True, html=LEGACY)
page(
    "a converted page of blocks with work, attachments, fromTemplate, a state, convertedAt and its legacy source",
    blocks_meta(
        work={"version": 2, "order": []},
        attachments=[],
        fromTemplate={"name": "report"},
        pageState="done",
        convertedAt=CONVERTED_AT,
    ),
    True,
    html=LEGACY,
)
# A revert drops pageType and the blocks, but a Yjs root type cannot be dropped, only emptied: the
# runners build a `blocks` root holding one entry, then delete the entry (`emptied`) or keep it (`live`).
page("a page reverted to HTML: pageType gone, its legacy source live again, the blocks root emptied", {}, True, html=LEGACY, blocks_root="emptied")
page("a page reverted to HTML with its other metadata kept", {"pageState": "done", "work": {"version": 2, "order": []}}, True, html=LEGACY, blocks_root="emptied")
page("an ordinary page whose blocks root still holds a block", {}, False, html=LEGACY, blocks_root="live")
page("a dashboard", {"pageType": "shell", "shell": {"version": 1, "items": {}, "order": []}}, True)
page("a dashboard whose blocks root is emptied", {"pageType": "shell", "shell": {"version": 1, "items": {}, "order": []}}, False, blocks_root="emptied")
page("a page of blocks with a legacy source and a layout", blocks_meta(layout="column"), False, html=LEGACY)
page("a page of blocks with a legacy source that is a template", blocks_meta(template={"name": "weekly", "description": ""}), False, html=LEGACY)
page("a page of blocks that is a template", blocks_meta(template={"name": "weekly", "description": ""}), False)
page("a page of blocks with a layout", blocks_meta(layout="column"), False)
page("a page of blocks with a canvas layout and its reason", blocks_meta(layout="canvas", layoutReason="a frame"), False)
page("a page of blocks with work that is not a work value", blocks_meta(work={"version": 2, "order": "x"}), False)
page("a page of blocks with attachments that are not descriptors", blocks_meta(attachments=[{"nope": 1}]), False)
page("a page of blocks with a fromTemplate that is not a mark", blocks_meta(fromTemplate="report"), False)
page("a page of blocks with a state that is not one", blocks_meta(pageState="soon"), False)
page("convertedAt that is a string", blocks_meta(convertedAt="2026-11-07"), False)
page("convertedAt that is a negative time", blocks_meta(convertedAt=-1), False)
page("convertedAt that is a fraction of a millisecond", blocks_meta(convertedAt=1.5), False)
page("convertedAt beyond what a browser number holds exactly", blocks_meta(convertedAt=2**53), False)
page("convertedAt with a legacy source on an ordinary page", {"convertedAt": CONVERTED_AT}, False, html=LEGACY)
page("convertedAt on an ordinary page", {"convertedAt": CONVERTED_AT}, False)
page("the retired convertedFrom on a page of blocks", blocks_meta(convertedFrom=bid(7)), False)
# A converted page keeps its HTML layout beside the legacy source (`legacyLayout`).
page("converted canvas retains its layout and reason", {'pageType': 'blocks', 'convertedAt': 1, 'legacyLayout': {'layout': 'canvas', 'layoutReason': 'A custom frame'}}, True)
page("converted column retains its layout", {'pageType': 'blocks', 'convertedAt': 1, 'legacyLayout': {'layout': 'column'}}, True)
page("legacy layout without conversion marker", {'pageType': 'blocks', 'legacyLayout': {'layout': 'full'}}, False)
page("legacy layout on ordinary page", {'legacyLayout': {'layout': 'full'}}, False)
page("legacy canvas without reason", {'pageType': 'blocks', 'convertedAt': 1, 'legacyLayout': {'layout': 'canvas'}}, False)
page("legacy noncanvas with reason", {'pageType': 'blocks', 'convertedAt': 1, 'legacyLayout': {'layout': 'column', 'layoutReason': 'extra'}}, False)
page("legacy layout with unknown field", {'pageType': 'blocks', 'convertedAt': 1, 'legacyLayout': {'layout': 'full', 'extra': True}}, False)
page("legacy layout has invalid type", {'pageType': 'blocks', 'convertedAt': 1, 'legacyLayout': 'canvas'}, False)
page_doc = {
    "format": "tmt-colab-blocks-page",
    "version": 1,
    "description": "Which metadata a page of blocks may carry (#6004), written by blocks-reference.py. Each case is a content document with an html text (empty unless the case gives `html`), no blocks root yet, a title and the meta given; valid ones are accepted and the others refused by the isolated decoder and the browser fold alike. A page of blocks keeps work, attachments, fromTemplate, a state and convertedAt (the time in ms it was converted in place), and never a template or a layout; convertedAt belongs to a page of blocks alone. Its html is empty on a new page, or the frozen legacy source of a page converted in place: it is never rendered and never writable. A case with `blocksRoot` also gives the document a `blocks` root with one entry, deleted again when it is `emptied`: a reverted page has no pageType but keeps that emptied root, which only a page without pageType may do, and not while it holds a block. A converted blocks page may also retain legacyLayout, a validated original layout restored on revert.",
    "cases": pages,
}
page_text = json.dumps(page_doc, ensure_ascii=False, indent=2) + "\n"

# Attachments on a page of blocks (#6190): which references a batch may add and which descriptors it
# may remove. A case gives the blocks before and after the batch, the descriptors the page holds
# (`current`, by attachment ID) and the change (`set`, `remove`); descriptors are sealed against the
# page's `source` (the html root: empty, or the frozen legacy source) unless `setSource` says other.
def aid(n):
    return f"{n:08x}-0000-4000-8000-000000000000"
TWIN = "00000001-0000-4000-8000-0000000000ff"
LEGACY_SOURCE = "<p>The old page.</p>"
def image(src, **extra):
    return block("image", props={"images": [{"src": src}]}, **extra)
def ref(n):
    return "colab-attachment:" + aid(n)
cases = []
def case(name, before, nxt, expect, current=(), source="", set=(), remove=(), set_source=None):
    entry = {"name": name, "source": source, "before": before, "next": nxt, "current": list(current)}
    if set:
        entry["set"] = list(set)
    if set_source is not None:
        entry["setSource"] = set_source
    if remove:
        entry["remove"] = list(remove)
    entry["expect"] = expect
    cases.append(entry)
A, B = bid(1), bid(2)
refused = {"refused": "attachment"}
invalid_change = {"refused": "invalid"}
unchanged = {"list": None}
case("a reference to a descriptor the page does not hold is refused", {}, {A: image(ref(1))}, refused)
case("the batch that adds the descriptor may add the image that shows it", {}, {A: image(ref(1))}, {"list": [aid(1)]}, set=[aid(1)])
case("a descriptor the page already holds serves a later batch with no change", {}, {A: image(ref(1))}, unchanged, current=[aid(1)])
case("the short form names the one descriptor with that prefix", {}, {A: image("colab-attachment:00000001")}, unchanged, current=[aid(1)])
case("a short form two descriptors share names neither", {}, {A: image("colab-attachment:00000001")}, refused, current=[aid(1), TWIN])
case("the full ID names one of two descriptors that share a prefix", {}, {A: image(ref(1))}, unchanged, current=[aid(1), TWIN])
case("a short form no descriptor has is refused", {}, {A: image("colab-attachment:00000003")}, refused, current=[aid(1)])
for bad_token in ("", "zz", "0000001", "00000001A", "00000001-0000-4000-8000-000000000009"):
    case(f"a malformed or unknown token {bad_token!r} is refused", {}, {A: image("colab-attachment:" + bad_token)}, refused, current=[aid(1)])
case("a file's href is a reference too", {}, {A: block("image", props={"files": [{"name": "a", "href": ref(1)}]})}, refused)
case("a file's href that names a held descriptor is admitted", {}, {A: block("image", props={"files": [{"name": "a", "href": ref(1)}]})}, unchanged, current=[aid(1)])
# A mockup's markup and each of its screens' markup (#8036) name attachments as an image does: the
# renderer resolves them through the page's list, so a batch may add only references it holds.
def mockup(markup, **extra):
    return block("mockup", props={"markup": markup}, **extra)
def screens(*markups, **extra):
    return block("mockup", props={"screens": [{"markup": m} for m in markups]}, **extra)
def shot(src):
    return f'<img src="{src}" alt="Step">'
case("a mockup's markup naming a descriptor the page does not hold is refused", {}, {A: mockup(shot(ref(1)))}, refused)
case("a mockup's markup naming a held descriptor is admitted", {}, {A: mockup(shot(ref(1)))}, unchanged, current=[aid(1)])
case("a mockup screen's markup is judged as the markup is", {}, {A: screens(shot(ref(1)), shot(ref(2)))}, refused, current=[aid(1)])
case("every screen naming a held descriptor is admitted", {}, {A: screens(shot(ref(1)), shot("colab-attachment:00000002"))}, unchanged, current=[aid(1), aid(2)])
case("a short form in markup two descriptors share names neither", {}, {A: mockup(shot("colab-attachment:00000001"))}, refused, current=[aid(1), TWIN])
case("a malformed token in markup is no reference and is left to the page check", {}, {A: mockup(shot("colab-attachment:0000001"))}, unchanged)
case("a mockup names an attachment only as an image's src, as its frame resolves it", {}, {A: mockup('<a href="' + ref(1) + '">Get</a><p>colab-attachment:00000001</p>')}, unchanged)
case("a descriptor a mockup screen shows cannot be removed", {A: screens(shot(ref(1)))}, {A: screens(shot(ref(1)))}, refused, current=[aid(1), aid(2)], remove=[aid(1)])
case("a set whose prefix a mockup's short reference already uses is refused", {A: mockup(shot("colab-attachment:00000001"))}, {A: mockup(shot("colab-attachment:00000001"))}, refused, current=[aid(1)], set=[TWIN])
case("an https source needs no attachment", {}, {A: image("https://example.com/a.png")}, unchanged)
case("a source that is no attachment reference is left to the block schema, which refuses a data URL", {}, {A: image("data:image/png;base64,AAAA")}, unchanged)
case("a reference already dangling in the base is not judged again", {A: image(ref(7))}, {A: image(ref(7)), B: image("https://example.com/b.png")}, unchanged)
case("bringing back a deleted block with a dangling reference is judged", {A: image(ref(7), deleted=5)}, {A: image(ref(7))}, refused)
case("a deleted block's reference is not live", {}, {A: image(ref(7), deleted=5)}, unchanged)
case("a descriptor a live block shows cannot be removed", {A: image(ref(1))}, {A: image(ref(1))}, refused, current=[aid(1), aid(2)], remove=[aid(1)])
case("nor by its short form", {A: image("colab-attachment:00000001")}, {A: image("colab-attachment:00000001")}, refused, current=[aid(1), aid(2)], remove=[aid(1)])
case("a descriptor no block shows is removed", {A: image(ref(1))}, {A: image(ref(1))}, {"list": [aid(1)]}, current=[aid(1), aid(2)], remove=[aid(2)])
case("deleting the block and removing its descriptor in one batch", {A: image(ref(1))}, {A: image(ref(1), deleted=9)}, {"list": [aid(2)]}, current=[aid(1), aid(2)], remove=[aid(1)])
case("removing a descriptor whose block was deleted earlier", {A: image(ref(1), deleted=9)}, {A: image(ref(1), deleted=9)}, {"list": [aid(2)]}, current=[aid(1), aid(2)], remove=[aid(1)])
case("swapping a re-sealed descriptor in when the block points at it", {A: image(ref(1))}, {A: image(ref(3))}, {"list": [aid(3)]}, current=[aid(1)], set=[aid(3)], remove=[aid(1)])
case("swapping it without pointing the block at it is refused", {A: image(ref(1))}, {A: image(ref(1))}, refused, current=[aid(1)], set=[aid(3)], remove=[aid(1)])
SHORT = "colab-attachment:00000001"
case("a set whose prefix a live short reference already uses is refused", {A: image(SHORT)}, {A: image(SHORT)}, refused, current=[aid(1)], set=[TWIN])
case("the same set is admitted while the reference is the full ID", {A: image(ref(1))}, {A: image(ref(1))}, {"list": [aid(1), TWIN]}, current=[aid(1)], set=[TWIN])
case("and while no live block uses the short form", {A: image(SHORT, deleted=5)}, {A: image(SHORT, deleted=5)}, {"list": [aid(1), TWIN]}, current=[aid(1)], set=[TWIN])
case("a prefix two descriptors already shared before the batch is not judged again", {A: image(SHORT)}, {A: image(SHORT)}, {"list": [aid(1), TWIN, aid(3)]}, current=[aid(1), TWIN], set=[aid(3)])
case("a set with another prefix leaves the short reference alone", {A: image(SHORT)}, {A: image(SHORT)}, {"list": [aid(1), aid(2)]}, current=[aid(1)], set=[aid(2)])
case("a set that resolves a dangling short reference is admitted", {A: image(SHORT)}, {A: image(SHORT)}, {"list": [aid(1)]}, current=[], set=[aid(1)])
case("swapping the one holder for a twin in one batch keeps the reference unambiguous", {A: image(SHORT)}, {A: image("colab-attachment:" + TWIN)}, {"list": [TWIN]}, current=[aid(1)], set=[TWIN], remove=[aid(1)])
case("bringing back a block whose short reference is ambiguous is judged like a new one and refused", {A: image(SHORT, deleted=5)}, {A: image(SHORT)}, refused, current=[aid(1), TWIN])
case("a descriptor sealed against another source is refused", {}, {}, invalid_change, set=[aid(1)], set_source="<p>another page</p>")
case("on a converted page the descriptors are bound to its frozen legacy source", {}, {A: image(ref(1))}, {"list": [aid(1)]}, source=LEGACY_SOURCE, set=[aid(1)])
case("removing what the page does not hold is refused", {}, {}, invalid_change, remove=[aid(9)])
case("a change that adds and removes the same ID is refused", {}, {}, invalid_change, current=[aid(1)], set=[aid(1)], remove=[aid(1)])
case("an empty change is no change", {}, {}, unchanged, current=[aid(1)])
# Which descriptors the 30-day sweep keeps on a page of blocks: those a block still references,
# live or deleted and not yet purged. A purged block is simply absent from `blocks`.
kept = []
def keeps(name, blocks, current, expect, source=""):
    kept.append({"name": name, "blocks": blocks, "source": source, "current": list(current), "expect": list(expect)})
keeps("a descriptor a live block references is kept", {A: image(ref(1))}, [aid(1)], [aid(1)])
keeps("a descriptor only a deleted block references is kept, so an undo or a restore keeps its image", {A: image(ref(1), deleted=5)}, [aid(1)], [aid(1)])
keeps("a purged block references nothing, so its descriptor is no longer kept", {}, [aid(1)], [])
keeps("a descriptor no block references is not kept", {A: image("https://example.com/a.png")}, [aid(1)], [])
keeps("only the referenced one of two descriptors is kept", {A: image(ref(2))}, [aid(1), aid(2)], [aid(2)])
keeps("two blocks that name one descriptor keep it once", {A: image(ref(1)), B: image(ref(1), deleted=5)}, [aid(1)], [aid(1)])
keeps("a file's href keeps its descriptor", {A: block("image", props={"files": [{"name": "a", "href": ref(1)}]})}, [aid(1)], [aid(1)])
keeps("a short reference keeps the one descriptor with that prefix", {A: image("colab-attachment:00000001")}, [aid(1), aid(2)], [aid(1)])
keeps("a short reference two descriptors share keeps both: a sweep only ever widens what is kept", {A: image("colab-attachment:00000001")}, [aid(1), TWIN], [aid(1), TWIN])
keeps("a reference to a descriptor the page does not hold keeps nothing", {A: image(ref(7))}, [aid(1)], [])
keeps("a malformed reference keeps nothing", {A: image("colab-attachment:zz")}, [aid(1)], [])
keeps("a mockup's markup keeps the descriptor it names", {A: mockup(shot(ref(1)))}, [aid(1), aid(2)], [aid(1)])
keeps("each mockup screen keeps the descriptor it names", {A: screens(shot(ref(1)), shot("colab-attachment:00000002"))}, [aid(1), aid(2), aid(3)], [aid(1), aid(2)])
keeps("a mockup's text or link naming an attachment keeps nothing", {A: mockup('<a href="' + ref(1) + '">Get</a>')}, [aid(1)], [])
keeps("a deleted mockup still keeps its descriptor until it is purged", {A: screens(shot(ref(1)), deleted=5)}, [aid(1)], [aid(1)])
keeps("a page with no descriptors keeps none", {A: image(ref(1))}, [], [])
# A converted page keeps its old HTML in the `html` root (the frozen legacy source), so a revert can
# bring it back with its files. That source can name an attachment outside an `<img>` (a
# design-system component asks for a download with a `colab-attachment:` string), and an HTML page
# keeps every listed descriptor so as never to parse it: so does a page of blocks with a legacy
# source, whatever the blocks reference.
keeps("a converted page keeps every listed descriptor though no block references one", {}, [aid(1), aid(2)], [aid(1), aid(2)], source=LEGACY)
keeps("a converted page keeps every listed descriptor beside the ones a block references", {A: image(ref(2))}, [aid(1), aid(2), aid(3)], [aid(1), aid(2), aid(3)], source=LEGACY)
keeps("a converted page whose source names a file in its own markup keeps it", {}, [aid(1)], [aid(1)], source='<button data-download="colab-attachment:' + aid(1) + '">Get</button>')
keeps("a page with an empty source narrows to the blocks, as a new page of blocks does", {A: image(ref(2))}, [aid(1), aid(2)], [aid(2)], source="")
descriptor = {
    "version": 1,
    "attachmentId": "<attachmentId>",
    "space": "a" * 32,
    "page": "20000000-0000-4000-8000-000000000091",
    "epoch": "1",
    "namespace": "content",
    "objectId": "a" * 64,
    "authorDevice": "20000000-0000-4000-8000-000000000093",
    "membershipRevision": "1",
    "source": {"kind": "document", "sourceDigest": "<sha256 of the source the descriptor was sealed against>"},
    "envelopeHash": "c" * 64,
    "signature": "<64 bytes of 0x01, base64url without padding>",
    "payloadSha256": "d" * 64,
    "payloadBytes": "10",
    "plaintextBytes": "5",
    "filename": "a.png",
    "mediaType": "image/png",
}
attach_doc = {
    "format": "tmt-colab-block-attachments",
    "version": 1,
    "description": "Which attachment references a batch on a page of blocks may add and which descriptors it may remove (#6190), written by blocks-reference.py and run by the native `blocks::attachments` and the browser's `admitAttachments` alike. A case lists the blocks before and after the batch, the descriptors the page holds (`current`, by attachment ID) and the typed change (`set`, `remove`); a descriptor is `descriptor` with its `attachmentId` set and its `sourceDigest` the sha256 (lowercase hex) of the case's `source` (the page's html root), or of `setSource` for the added ones. `expect` is the list the page holds afterwards (`list`, by ID; null when the change leaves it as it is) or a refusal: `attachment` (a reference no descriptor names, or a removal of one a live block shows) or `invalid` (a change the shared attachment rules refuse). The rules are checked when a batch is admitted, not when a state is folded: two writers can leave a dangling reference on a merged page, which must still fold.",
    "descriptor": descriptor,
    "cases": cases,
    "kept": kept,
    "keptDescription": "Which descriptors the 30-day sweep keeps on a page of blocks (#6190), run by the native `blocks::attachments::referenced` (which takes the `source` too): a descriptor stays while any block that is on the page, live or deleted and not yet purged, references it, or while the `html` root holds a frozen legacy source (`source`, empty on a page that was never converted), which keeps every listed descriptor, and is swept on the same schedule as a file whose reference left an HTML page's source once none does. `current` is the page's descriptor list (by ID); `expect` the IDs kept.",
}
attach_text = json.dumps(attach_doc, ensure_ascii=False, indent=2) + "\n"

outputs = [(OUT, text, f"{len(valid)} valid, {len(invalid)} invalid, {len(autolink)} autolink"), (PAGES, page_text, f"{len(pages)} cases"), (ATTACHMENTS, attach_text, f"{len(cases)} cases")]
for path, body, summary in outputs:
    if "--write" in sys.argv:
        path.write_text(body, encoding="utf-8")
        print(f"wrote {path.name}: {summary}")
    else:
        if path.read_text(encoding="utf-8") != body:
            sys.exit(f"{path.name} differs from this script; run it with --write")
        print(f"{path.name} matches: {summary}")
