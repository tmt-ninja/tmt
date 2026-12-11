use super::*;

fn bid(n: u32) -> String {
    format!("10000000-0000-4000-8000-{n:012}")
}
fn at() -> Value {
    json!({"timeMs": 1_700_000_000_000_u64})
}
fn run(base: &Value, ops: Value) -> Result<Applied> {
    apply(base, &json!({"ops": ops}), &at())
}
fn must(base: &Value, ops: Value) -> Applied {
    run(base, ops).unwrap()
}
fn insert(n: u32, kind: &str) -> Value {
    json!({"op": "insert", "id": bid(n), "type": kind})
}
fn empty() -> Value {
    schema::empty()
}
/// The ids of a parent's children in page order, tombstones included.
fn order(doc: &Value, parent: &str) -> Vec<String> {
    let mut kids: Vec<(&str, &str)> = doc
        .as_object()
        .unwrap()
        .iter()
        .filter(|(_, b)| b["parent"] == parent)
        .map(|(k, b)| (b["pos"].as_str().unwrap(), k.as_str()))
        .collect();
    kids.sort_unstable();
    kids.into_iter().map(|k| k.1.to_owned()).collect()
}

#[test]
fn a_page_is_built_by_inserts_and_keeps_its_order() {
    let a = must(
        &empty(),
        json!([
            {"op": "insert", "id": bid(1), "type": "heading", "props": {"level": 2}, "text": "Plan"},
            insert(2, "paragraph"),
            {"op": "insert", "id": bid(3), "type": "card", "props": {"title": "Notes"}},
            {"op": "insert", "id": bid(4), "type": "list", "parent": bid(3), "text": "one"},
            {"op": "insert", "id": bid(5), "type": "list", "parent": bid(3), "text": "two"},
            {"op": "insert", "id": bid(6), "type": "todo", "after": null},
        ]),
    );
    assert_eq!(order(&a.next, ROOT), [bid(6), bid(1), bid(2), bid(3)]);
    assert_eq!(order(&a.next, &bid(3)), [bid(4), bid(5)]);
    assert_eq!(a.next[bid(1)]["text"], json!({"s": "Plan", "marks": []}));
    assert_eq!(a.steps.len(), 6);
    assert_eq!(a.receipt["ops"][0], json!({"op": "insert", "id": bid(1)}));
    schema::validate(&a.next).unwrap();

    // After a named block, between two others.
    let b = must(
        &a.next,
        json!([{"op": "insert", "id": bid(7), "type": "paragraph", "after": bid(1)}]),
    );
    assert_eq!(
        order(&b.next, ROOT),
        [bid(6), bid(1), bid(7), bid(2), bid(3)]
    );
}

#[test]
fn inserts_are_refused_for_every_closed_rule() {
    let base = must(
        &empty(),
        json!([
            insert(1, "card"),
            insert(2, "paragraph"),
            insert(3, "table")
        ]),
    )
    .next;
    let refused = |op: Value, why: Refusal| assert_eq!(run(&base, json!([op])).unwrap_err(), why);
    refused(insert(1, "paragraph"), Refusal::Invalid); // id taken
    refused(insert(9, "row"), Refusal::Invalid); // rows come only from table add-row
    refused(insert(9, "banner"), Refusal::Invalid);
    refused(
        json!({"op": "insert", "id": bid(9), "type": "card", "parent": bid(1)}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "insert", "id": bid(9), "type": "paragraph", "parent": bid(2)}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "insert", "id": bid(9), "type": "paragraph", "parent": bid(77)}),
        Refusal::NotFound,
    );
    refused(
        json!({"op": "insert", "id": bid(9), "type": "paragraph", "after": bid(1), "parent": bid(1)}),
        Refusal::BadAfter,
    );
    refused(
        json!({"op": "insert", "id": bid(9), "type": "paragraph", "after": bid(77)}),
        Refusal::BadAfter,
    );
    refused(
        json!({"op": "insert", "id": bid(9), "type": "paragraph", "props": {"colour": "red"}}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "insert", "id": bid(9), "type": "heading", "props": {"level": 4}}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "insert", "id": bid(9), "type": "table", "text": "x"}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "insert", "id": bid(9), "type": "mockup"}),
        Refusal::Invalid,
    ); // no markup
    refused(
        json!({"op": "insert", "id": "not-an-id", "type": "paragraph"}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "insert", "id": bid(9), "type": "paragraph", "text": "bell\u{7}"}),
        Refusal::Invalid,
    );
    // One bad op refuses the batch, and the page is not touched.
    assert!(
        run(
            &base,
            json!([insert(8, "paragraph"), insert(1, "paragraph")])
        )
        .is_err()
    );
}

#[test]
fn a_full_page_refuses_more_blocks_as_capacity() {
    let mut doc = empty();
    for chunk in 0..8 {
        let ops: Vec<Value> = (0..256)
            .map(|i| insert(chunk * 256 + i + 1, "paragraph"))
            .collect();
        doc = must(&doc, json!(ops)).next;
    }
    assert_eq!(doc.as_object().unwrap().len(), limits::BLOCKS);
    assert_eq!(
        run(&doc, json!([insert(9000, "paragraph")])).unwrap_err(),
        Refusal::Capacity
    );
}

#[test]
fn move_re_parents_orders_and_keeps_the_subtree() {
    let base = must(
        &empty(),
        json!([
            insert(1, "card"),
            insert(2, "paragraph"),
            insert(3, "paragraph"),
            {"op": "insert", "id": bid(4), "type": "paragraph", "parent": bid(1)},
        ]),
    )
    .next;
    let moved = must(
        &base,
        json!([{"op": "move", "id": bid(3), "parent": bid(1), "after": null}]),
    );
    assert_eq!(order(&moved.next, &bid(1)), [bid(3), bid(4)]);
    assert_eq!(order(&moved.next, ROOT), [bid(1), bid(2)]);
    // Back to the page, ahead of the card: a card carries its children with it.
    let back = must(
        &moved.next,
        json!([
            {"op": "move", "id": bid(3), "parent": "root", "after": null},
            {"op": "move", "id": bid(1), "after": null},
        ]),
    );
    assert_eq!(order(&back.next, ROOT), [bid(1), bid(3), bid(2)]);
    assert_eq!(order(&back.next, &bid(1)), [bid(4)]);
    let refused = |op: Value, why: Refusal| assert_eq!(run(&base, json!([op])).unwrap_err(), why);
    refused(
        json!({"op": "move", "id": bid(1), "parent": bid(1)}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "move", "id": bid(2), "parent": bid(3)}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "move", "id": bid(2), "after": bid(4)}),
        Refusal::BadAfter,
    );
    refused(
        json!({"op": "move", "id": bid(2), "after": bid(2)}),
        Refusal::BadAfter,
    );
    refused(json!({"op": "move", "id": bid(77)}), Refusal::NotFound);
}

#[test]
fn props_set_and_unset_by_key_under_the_type_schema() {
    let base = must(&empty(), json!([insert(1, "todo")])).next;
    let a = must(
        &base,
        json!([{"op": "props", "id": bid(1), "set": {"checked": true, "due": "2026-11-30"}}]),
    );
    assert_eq!(
        a.next[bid(1)]["props"],
        json!({"checked": true, "due": "2026-11-30"})
    );
    let b = must(
        &a.next,
        json!([{"op": "props", "id": bid(1), "unset": ["due"], "set": {"indent": 2}}]),
    );
    assert_eq!(
        b.next[bid(1)]["props"],
        json!({"checked": true, "indent": 2})
    );
    for bad in [
        json!({"set": {"checked": "yes"}}),
        json!({"set": {"indent": 3}}),
        json!({"set": {"nope": 1}}),
        json!({"set": {"indent": 1}, "unset": ["indent"]}),
        json!({}),
    ] {
        let mut op = json!({"op": "props", "id": bid(1)});
        op.as_object_mut()
            .unwrap()
            .extend(bad.as_object().unwrap().clone());
        assert_eq!(
            run(&base, json!([op])).unwrap_err(),
            Refusal::Invalid,
            "{bad}"
        );
    }
    assert_eq!(
        run(
            &base,
            json!([{"op":"props","id":bid(1),"set":{"due":"30/11/2026"}}])
        )
        .unwrap_err(),
        Refusal::TodoDue
    );
    assert_eq!(
        run(
            &base,
            json!([{"op": "props", "id": bid(2), "set": {"checked": true}}])
        )
        .unwrap_err(),
        Refusal::NotFound
    );
}

#[test]
fn a_question_is_asked_with_a_description_and_a_one_line_title() {
    let ask = |text: &str, props: Value| json!([{"op": "insert", "id": bid(1), "type": "question", "text": text, "props": props}]);
    // A titled question needs a description that says something.
    for props in [json!({}), json!({"description": " \n "})] {
        assert_eq!(
            run(&empty(), ask("Ship it?", props.clone())).unwrap_err(),
            Refusal::QuestionDescription,
            "{props}"
        );
    }
    let described = must(
        &empty(),
        ask(
            "Ship it?",
            json!({"description": "CI is green.\nWaiting moves it to Monday."}),
        ),
    )
    .next;
    // Once there it cannot be removed or blanked, while other props still change.
    for change in [
        json!({"unset": ["description"]}),
        json!({"set": {"description": ""}}),
    ] {
        let mut op = json!({"op": "props", "id": bid(1)});
        op.as_object_mut()
            .unwrap()
            .extend(change.as_object().unwrap().clone());
        assert_eq!(
            run(&described, json!([op])).unwrap_err(),
            Refusal::QuestionDescription,
            "{change}"
        );
    }
    must(
        &described,
        json!([{"op": "props", "id": bid(1), "set": {"description": "Changed.", "kind": "short"}}]),
    );

    // The browser's new block has no title yet, and a question made before the prop keeps its
    // other edits.
    let untitled = must(&empty(), json!([insert(1, "question")])).next;
    let old = must(
        &untitled,
        json!([{"op": "text", "id": bid(1), "set": "Ship it?", "base": ""}]),
    )
    .next;
    must(
        &old,
        json!([{"op": "props", "id": bid(1), "set": {"choices": ["Yes", "No"]}}]),
    );

    // A title is at most 200 code points when it is written or grows.
    let limit = "題".repeat(limits::QUESTION_TITLE_POINTS);
    let over = format!("{limit}題");
    assert_eq!(
        run(&empty(), ask(&over, json!({"description": "Why."}))).unwrap_err(),
        Refusal::QuestionTitle
    );
    must(&empty(), ask(&limit, json!({"description": "Why."})));
    assert_eq!(
        run(
            &old,
            json!([{"op": "text", "id": bid(1), "set": over, "base": "Ship it?"}])
        )
        .unwrap_err(),
        Refusal::QuestionTitle
    );
    // A longer title from before the limit can still be shortened.
    let mut long = old.clone();
    long[bid(1)]["text"]["s"] = json!(format!("{over}題題"));
    must(
        &long,
        json!([{"op": "text", "id": bid(1), "set": over, "base": format!("{over}題題")}]),
    );
}

fn page_with_text(text: &str) -> Value {
    must(
        &empty(),
        json!([{"op": "insert", "id": bid(1), "type": "paragraph", "text": text}]),
    )
    .next
}
fn text_of(doc: &Value) -> String {
    doc[bid(1)]["text"]["s"].as_str().unwrap().to_owned()
}

#[test]
fn find_replace_needs_exactly_one_match() {
    let base = page_with_text("one two three");
    let a = must(
        &base,
        json!([{"op": "text", "id": bid(1), "replace": {"find": "two", "with": "2"}}]),
    );
    assert_eq!(text_of(&a.next), "one 2 three");
    assert_eq!(
        a.steps,
        [Step::Splice {
            id: bid(1),
            column: None,
            from: 4,
            to: 7,
            text: "2".into()
        }]
    );
    let run_find = |find: &str| {
        run(
            &base,
            json!([{"op": "text", "id": bid(1), "replace": {"find": find, "with": "x"}}]),
        )
    };
    assert_eq!(run_find("four").unwrap_err(), Refusal::TextNotFound);
    assert_eq!(run_find("e").unwrap_err(), Refusal::TextAmbiguous);
    assert_eq!(run_find("").unwrap_err(), Refusal::Invalid);
}

#[test]
fn whole_text_set_merges_with_what_the_page_holds_now() {
    let base = page_with_text("The quick brown fox jumps");
    // Someone else changed "brown" while the agent read the old text.
    let theirs = must(
        &base,
        json!([{"op": "text", "id": bid(1), "replace": {"find": "brown", "with": "red"}}]),
    )
    .next;
    let ops = json!([{"op": "text", "id": bid(1), "base": "The quick brown fox jumps", "set": "The quick brown fox leaps"}]);
    let merged = must(&theirs, ops);
    assert_eq!(text_of(&merged.next), "The quick red fox leaps");
    assert_eq!(merged.receipt["droppedHunks"], json!([]));
    // An overlap keeps the page's text and reports the agent's hunk.
    let ops = json!([{"op": "text", "id": bid(1), "base": "The quick brown fox jumps", "set": "The quick BROWN fox jumps"}]);
    let overlap = must(&theirs, ops);
    assert_eq!(text_of(&overlap.next), "The quick red fox jumps");
    assert_eq!(overlap.receipt["droppedHunks"][0]["id"], bid(1));
    assert!(overlap.steps.is_empty());
    assert_eq!(
        run(&base, json!([{"op": "text", "id": bid(1), "set": "x"}])).unwrap_err(),
        Refusal::Invalid
    ); // no base
}

#[test]
fn marks_are_set_cleared_and_split_by_an_edit() {
    let base = page_with_text("hello world");
    let a = must(
        &base,
        json!([
            {"op": "text", "id": bid(1), "format": {"from": 0, "to": 5, "mark": "bold", "value": true}},
            {"op": "text", "id": bid(1), "format": {"from": 6, "to": 11, "mark": "link", "value": "https://example.com/a"}},
        ]),
    );
    assert_eq!(
        a.next[bid(1)]["text"]["marks"],
        json!([
            {"from": 0, "to": 5, "mark": "bold"},
            {"from": 6, "to": 11, "mark": "link", "value": "https://example.com/a"}
        ])
    );
    // Typing inside a marked run splits it: the new text carries no mark.
    let b = must(
        &a.next,
        json!([{"op": "text", "id": bid(1), "replace": {"find": "ell", "with": "ELL"}}]),
    );
    assert_eq!(
        b.next[bid(1)]["text"]["marks"],
        json!([
            {"from": 0, "to": 1, "mark": "bold"},
            {"from": 4, "to": 5, "mark": "bold"},
            {"from": 6, "to": 11, "mark": "link", "value": "https://example.com/a"}
        ])
    );
    let c = must(
        &b.next,
        json!([{"op": "text", "id": bid(1), "format": {"from": 0, "to": 11, "mark": "link", "value": null}}]),
    );
    assert_eq!(c.next[bid(1)]["text"]["marks"].as_array().unwrap().len(), 2);
    for bad in [
        json!({"from": 0, "to": 12, "mark": "bold", "value": true}),
        json!({"from": 3, "to": 3, "mark": "bold", "value": true}),
        json!({"from": 0, "to": 4, "mark": "overline", "value": true}),
        json!({"from": 0, "to": 4, "mark": "link", "value": "javascript:alert(1)"}),
        json!({"from": 0, "to": 4, "mark": "color", "value": "#ff0000"}),
        json!({"from": 0, "to": 4, "mark": "highlight", "value": true}),
        json!({"from": 0, "to": 4, "mark": "strike", "value": "yes"}),
        json!({"from": 0, "to": 4, "mark": "bold", "value": "yes"}),
        json!({"from": 0, "to": 4, "mark": "agent", "value": true}),
    ] {
        assert_eq!(
            run(&base, json!([{"op": "text", "id": bid(1), "format": bad}])).unwrap_err(),
            Refusal::Invalid,
            "{bad}"
        );
    }
    // Code and question text carry no marks.
    let code = must(
        &empty(),
        json!([{"op": "insert", "id": bid(2), "type": "code", "text": "let x"}]),
    )
    .next;
    let marked = json!([{"op": "text", "id": bid(2), "format": {"from": 0, "to": 3, "mark": "bold", "value": true}}]);
    assert_eq!(run(&code, marked).unwrap_err(), Refusal::Invalid);
}

#[test]
fn autolink_links_the_urls_an_op_writes() {
    let link = |from: u64, to: u64, url: &str| json!({"from": from, "to": to, "mark": "link", "value": url});
    // An inserted block's text: each bare URL, without its sentence's full stop.
    let a = must(
        &empty(),
        json!([
            {"op": "insert", "id": bid(1), "type": "paragraph", "text": "See https://a.example. And (https://b.example/x)", "autolink": true},
            {"op": "insert", "id": bid(2), "type": "paragraph", "text": "No https://c.example"},
            {"op": "insert", "id": bid(3), "type": "code", "text": "https://d.example", "autolink": true},
        ]),
    );
    assert_eq!(
        a.next[bid(1)]["text"]["marks"],
        json!([
            link(4, 21, "https://a.example"),
            link(28, 47, "https://b.example/x")
        ])
    );
    assert_eq!(a.next[bid(2)]["text"]["marks"], json!([])); // not asked
    assert_eq!(a.next[bid(3)]["text"]["marks"], json!([])); // code text carries no marks
    schema::validate(&a.next).unwrap();

    // A replace links only what it wrote: a bare URL elsewhere in the text stays as it is.
    let base = page_with_text("old https://keep.example and x");
    let b = must(
        &base,
        json!([{"op": "text", "id": bid(1), "replace": {"find": "and x", "with": "and https://new.example"}, "autolink": true}]),
    );
    assert_eq!(
        b.next[bid(1)]["text"]["marks"],
        json!([link(29, 48, "https://new.example")])
    );

    // A merged set: each hunk's text lands where the earlier hunks moved it.
    let c = must(
        &base,
        json!([{"op": "text", "id": bid(1), "base": "old https://keep.example and x", "set": "older https://keep.example and http://y.example", "autolink": true}]),
    );
    assert_eq!(
        text_of(&c.next),
        "older https://keep.example and http://y.example"
    );
    assert_eq!(
        c.next[bid(1)]["text"]["marks"],
        json!([link(31, 47, "http://y.example")])
    );

    // A table's new and set cells.
    let table = must(&empty(), json!([
        {"op": "insert", "id": bid(1), "type": "table", "props": {"columns": [{"id": "a", "name": "Link"}]}},
    ])).next;
    let d = must(
        &table,
        json!([
            {"op": "table", "id": bid(1), "action": "add-row", "row": bid(10), "cells": {"a": "https://row.example"}, "autolink": true},
            {"op": "table", "id": bid(1), "action": "add-row", "row": bid(11), "cells": {"a": "plain"}},
            {"op": "table", "id": bid(1), "action": "set-cell", "row": bid(11), "column": "a", "text": "see https://cell.example", "autolink": true},
        ]),
    );
    assert_eq!(
        d.next[bid(10)]["cells"]["a"]["marks"],
        json!([link(0, 19, "https://row.example")])
    );
    assert_eq!(
        d.next[bid(11)]["cells"]["a"]["marks"],
        json!([link(4, 24, "https://cell.example")])
    );
    assert_eq!(
        run(&base, json!([{"op": "text", "id": bid(1), "replace": {"find": "and x", "with": "and y"}, "autolink": "yes"}])).unwrap_err(),
        Refusal::Invalid
    );
}

/// The text a writer gets by replaying an applied batch's steps on the block's text before it.
fn replayed(before: &Value, applied: &Applied, key: &str) -> Value {
    let mut text = match before.get(key) {
        Some(block) => RichText::from_value(&block["text"], true, 1 << 20).unwrap(),
        None => RichText::plain(""),
    };
    for step in &applied.steps {
        match step {
            Step::Put { id, block } if id == key => {
                text = RichText::from_value(&block["text"], true, 1 << 20).unwrap();
            }
            Step::Splice {
                id,
                from,
                to,
                text: with,
                ..
            } if id == key => text.splice(*from, *to, with),
            Step::Format {
                id,
                from,
                to,
                mark,
                value,
                ..
            } if id == key => text.format(*from, *to, mark, value.as_deref()).unwrap(),
            _ => {}
        }
    }
    text.to_value()
}

#[test]
fn markdown_turns_what_an_op_writes_into_marks() {
    let mark = |from: u64, to: u64, name: &str| json!({"from": from, "to": to, "mark": name});
    let valued = |from: u64, to: u64, name: &str, value: &str| json!({"from": from, "to": to, "mark": name, "value": value});
    // An inserted block: every construct, then autolink on the converted text.
    let a = must(
        &empty(),
        json!([
            {"op": "insert", "id": bid(1), "type": "paragraph", "text": "**Fri**, ~~restart~~ `serve`, [guide](https://g.example) [now]{.highlight-yellow .color-red} https://x.example", "markdown": true, "autolink": true},
            {"op": "insert", "id": bid(2), "type": "paragraph", "text": "**kept**"},
            {"op": "insert", "id": bid(3), "type": "code", "text": "**code**", "markdown": true},
        ]),
    );
    assert_eq!(
        a.next[bid(1)]["text"],
        json!({"s": "Fri, restart serve, guide now https://x.example", "marks": [
            mark(0, 3, "bold"),
            mark(5, 12, "strike"),
            mark(13, 18, "code"),
            valued(20, 25, "link", "https://g.example"),
            valued(26, 29, "color", "red"),
            valued(26, 29, "highlight", "yellow"),
            valued(30, 47, "link", "https://x.example"),
        ]})
    );
    assert_eq!(replayed(&empty(), &a, &bid(1)), a.next[bid(1)]["text"]);
    assert_eq!(text_of_block(&a.next, 2), "**kept**"); // not asked
    assert_eq!(text_of_block(&a.next, 3), "**code**"); // code text stays literal
    schema::validate(&a.next).unwrap();

    // A replace converts what it wrote; literal Markdown elsewhere stays.
    let base = page_with_text("keep *this* and x");
    let b = must(
        &base,
        json!([{"op": "text", "id": bid(1), "replace": {"find": "and x", "with": "and **y**"}, "markdown": true}]),
    );
    assert_eq!(
        b.next[bid(1)]["text"],
        json!({"s": "keep *this* and y", "marks": [mark(16, 17, "bold")]})
    );
    assert_eq!(replayed(&base, &b, &bid(1)), b.next[bid(1)]["text"]);

    // A merged set: delimiters written around kept text convert, after a concurrent edit moved it.
    let moved = must(
        &base,
        json!([{"op": "text", "id": bid(1), "replace": {"find": "keep", "with": "please keep"}}]),
    )
    .next;
    let c = must(
        &moved,
        json!([{"op": "text", "id": bid(1), "base": "keep *this* and x", "set": "keep *this* and **x**", "markdown": true}]),
    );
    assert_eq!(
        c.next[bid(1)]["text"],
        json!({"s": "please keep *this* and x", "marks": [mark(23, 24, "bold")]})
    );
    assert_eq!(replayed(&moved, &c, &bid(1)), c.next[bid(1)]["text"]);

    // A table's new and set cells.
    let table = must(&empty(), json!([
        {"op": "insert", "id": bid(1), "type": "table", "props": {"columns": [{"id": "a", "name": "Note"}]}},
    ])).next;
    let d = must(
        &table,
        json!([
            {"op": "table", "id": bid(1), "action": "add-row", "row": bid(10), "cells": {"a": "_new_"}, "markdown": true},
            {"op": "table", "id": bid(1), "action": "add-row", "row": bid(11), "cells": {"a": "plain"}},
            {"op": "table", "id": bid(1), "action": "set-cell", "row": bid(11), "column": "a", "text": "[x]{.underline}", "markdown": true},
        ]),
    );
    assert_eq!(
        d.next[bid(10)]["cells"]["a"],
        json!({"s": "new", "marks": [mark(0, 3, "italic")]})
    );
    assert_eq!(
        d.next[bid(11)]["cells"]["a"],
        json!({"s": "x", "marks": [mark(0, 1, "underline")]})
    );
    assert_eq!(
        run(&base, json!([{"op": "text", "id": bid(1), "replace": {"find": "and x", "with": "and y"}, "markdown": 1}])).unwrap_err(),
        Refusal::Invalid
    );
}

#[test]
fn paragraph_markdown_turns_written_leading_markers_into_document_blocks() {
    let initial = must(
        &empty(),
        json!([
            {"op":"insert", "id":bid(1), "type":"paragraph", "text":"> **Quoted** text", "markdown":true},
            {"op":"insert", "id":bid(2), "type":"paragraph", "text":"---", "markdown":true},
            {"op":"insert", "id":bid(3), "type":"paragraph", "text":"Original."},
            {"op":"insert", "id":bid(4), "type":"paragraph", "text":"Replace this"},
            {"op":"insert", "id":bid(5), "type":"paragraph", "text":"> Old marker"},
            {"op":"insert", "id":bid(6), "type":"paragraph", "text":r"\> Literal", "markdown":true},
            {"op":"insert", "id":bid(7), "type":"paragraph", "text":r"\---", "markdown":true},
            {"op":"insert", "id":bid(8), "type":"code", "text":"---", "markdown":true},
            {"op":"insert", "id":bid(9), "type":"paragraph", "text":"> Opt out", "markdown":false},
            {"op":"insert", "id":bid(10), "type":"paragraph", "text":"--- inline", "markdown":true},
            {"op":"insert", "id":bid(11), "type":"table", "props":{"columns":[{"id":"a","name":"Note"}]}},
            {"op":"table", "id":bid(11), "action":"add-row", "row":bid(12), "cells":{"a":"> **Cell**"}, "markdown":true}
        ]),
    );
    let base = initial.next;
    assert_eq!(base[bid(1)]["type"], "quote");
    assert_eq!(
        base[bid(1)]["text"],
        json!({
            "s":"Quoted text","marks":[{"from":0,"to":6,"mark":"bold"}]
        })
    );
    assert_eq!(base[bid(2)]["type"], "divider");
    assert!(base[bid(2)].get("text").is_none());
    assert_eq!(
        base[bid(12)]["cells"]["a"],
        json!({
            "s":"> Cell","marks":[{"from":2,"to":6,"mark":"bold"}]
        })
    );
    for (id, kind, text) in [
        (6, "paragraph", "> Literal"),
        (7, "paragraph", "---"),
        (8, "code", "---"),
        (9, "paragraph", "> Opt out"),
        (10, "paragraph", "--- inline"),
    ] {
        assert_eq!(base[bid(id)]["type"], kind);
        assert_eq!(base[bid(id)]["text"]["s"], text);
    }

    let remote = must(&base, json!([
        {"op":"text", "id":bid(3), "replace":{"find":"Original.","with":"Original. Remote addition."}}
    ])).next;
    let changed = must(
        &remote,
        json!([
            {"op":"text", "id":bid(3), "base":"Original.", "set":"> Original.", "markdown":true},
            {"op":"text", "id":bid(4), "replace":{"find":"Replace this","with":"---"}, "markdown":true},
            {"op":"text", "id":bid(5), "replace":{"find":"marker","with":"**marker**"}, "markdown":true},
            {"op":"text", "id":bid(6), "replace":{"find":"Literal","with":"Still literal"}, "markdown":true},
            {"op":"text", "id":bid(7), "base":"---", "set":"--- ", "markdown":true}
        ]),
    );
    assert_eq!(changed.next[bid(3)]["type"], "quote");
    assert_eq!(
        changed.next[bid(3)]["text"]["s"],
        "Original. Remote addition."
    );
    assert_eq!(changed.next[bid(4)]["type"], "divider");
    assert!(changed.next[bid(4)].get("text").is_none());
    assert_eq!(changed.next[bid(4)]["pos"], remote[bid(4)]["pos"]);
    assert_eq!(changed.next[bid(5)]["type"], "paragraph");
    assert_eq!(changed.next[bid(5)]["text"]["s"], "> Old marker");
    assert_eq!(changed.next[bid(6)]["type"], "paragraph");
    assert_eq!(changed.next[bid(7)]["type"], "paragraph");
    schema::validate(&changed.next).unwrap();
}

fn text_of_block(doc: &Value, n: u32) -> String {
    doc[bid(n)]["text"]["s"].as_str().unwrap().to_owned()
}

#[test]
fn delete_is_a_tombstone_and_restore_brings_it_back() {
    let base = must(
        &empty(),
        json!([insert(1, "paragraph"), insert(2, "paragraph")]),
    )
    .next;
    let gone = must(&base, json!([{"op": "delete", "id": bid(1)}]));
    assert_eq!(gone.next[bid(1)]["deleted"], 1_700_000_000_000_u64);
    assert_eq!(
        gone.steps,
        [Step::Delete {
            id: bid(1),
            at: 1_700_000_000_000
        }]
    );
    // Idempotent: nothing to replay the second time, and an edit of a deleted block still merges.
    assert!(
        must(&gone.next, json!([{"op": "delete", "id": bid(1)}]))
            .steps
            .is_empty()
    );
    must(
        &gone.next,
        json!([{"op": "props", "id": bid(1), "set": {"tone": "muted"}}]),
    );
    let back = must(&gone.next, json!([{"op": "restore", "id": bid(1)}]));
    assert!(back.next[bid(1)].get("deleted").is_none());
    assert!(
        must(&back.next, json!([{"op": "restore", "id": bid(1)}]))
            .steps
            .is_empty()
    );
    // A block that compaction purged is not found, restore included.
    assert_eq!(
        run(&base, json!([{"op": "restore", "id": bid(9)}])).unwrap_err(),
        Refusal::NotFound
    );
}

#[test]
fn tables_have_columns_rows_and_cells() {
    let col = |id: &str, name: &str| json!({"id": id, "name": name});
    let base = must(&empty(), json!([
        {"op": "insert", "id": bid(1), "type": "table", "props": {"columns": [col("a", "Name"), col("b", "State")]}},
    ])).next;
    let a = must(
        &base,
        json!([
            {"op": "table", "id": bid(1), "action": "add-row", "row": bid(10), "cells": {"a": "alpha"}},
            {"op": "table", "id": bid(1), "action": "add-row", "row": bid(11), "after": null, "cells": {"a": "zero", "b": "open"}},
            {"op": "table", "id": bid(1), "action": "set-cell", "row": bid(10), "column": "b", "text": "done"},
        ]),
    );
    assert_eq!(order(&a.next, &bid(1)), [bid(11), bid(10)]);
    assert_eq!(
        a.next[bid(10)]["cells"]["b"],
        json!({"s": "done", "marks": []})
    );
    assert_eq!(a.next[bid(10)]["type"], "row");
    assert!(a.steps.contains(&Step::Cell {
        id: bid(10),
        column: "b".into()
    }));
    // A cell edit merges like any text.
    let b = must(
        &a.next,
        json!([{"op": "table", "id": bid(1), "action": "set-cell", "row": bid(11), "column": "b", "base": "open", "text": "opened"}]),
    );
    assert_eq!(b.next[bid(11)]["cells"]["b"]["s"], "opened");
    let c = must(
        &b.next,
        json!([
            {"op": "table", "id": bid(1), "action": "add-column", "column": col("c", "Owner"), "after": "a"},
            {"op": "table", "id": bid(1), "action": "rename-column", "column": "b", "name": "Status"},
            {"op": "table", "id": bid(1), "action": "move-column", "column": "c", "after": null},
            {"op": "table", "id": bid(1), "action": "remove-row", "row": bid(10)},
        ]),
    );
    let names: Vec<&str> = c.next[bid(1)]["props"]["columns"]
        .as_array()
        .unwrap()
        .iter()
        .map(|c| c["name"].as_str().unwrap())
        .collect();
    assert_eq!(names, ["Owner", "Name", "Status"]);
    assert!(c.next[bid(10)].get("deleted").is_some());
    // Removing a column leaves cell text behind; it is still a valid page.
    let d = must(
        &c.next,
        json!([{"op": "table", "id": bid(1), "action": "remove-column", "column": "b"}]),
    );
    assert!(d.next[bid(11)]["cells"].get("b").is_some());
    let refused = |op: Value, why: Refusal| assert_eq!(run(&a.next, json!([op])).unwrap_err(), why);
    refused(
        json!({"op": "table", "id": bid(1), "action": "add-row", "row": bid(12), "cells": {"zzz": "x"}}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "table", "id": bid(1), "action": "add-row", "row": bid(12), "after": bid(99)}),
        Refusal::BadAfter,
    );
    refused(
        json!({"op": "table", "id": bid(1), "action": "add-column", "column": col("a", "Dup")}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "table", "id": bid(1), "action": "rename-column", "column": "q", "name": "x"}),
        Refusal::NotFound,
    );
    refused(
        json!({"op": "table", "id": bid(1), "action": "remove-row", "row": bid(1)}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "table", "id": bid(1), "action": "explode"}),
        Refusal::Invalid,
    );
    refused(
        json!({"op": "table", "id": bid(2), "action": "add-row", "row": bid(12)}),
        Refusal::NotFound,
    );
    // Rows can be deleted and restored like any block, and are never inserted as blocks.
    refused(
        json!({"op": "insert", "id": bid(12), "type": "row", "parent": bid(1)}),
        Refusal::Invalid,
    );
}

#[test]
fn a_batch_is_closed() {
    let base = empty();
    let attribution = at();
    for body in [
        json!({"ops": []}),
        json!({"ops": [{"op": "frobnicate"}]}),
        json!({"ops": [insert(1, "paragraph")], "extra": 1}),
        json!({"nops": []}),
    ] {
        assert!(apply(&base, &body, &attribution).is_err(), "{body}");
    }
    let many: Vec<Value> = (0..=limits::BLOCK_BATCH_OPS as u32)
        .map(|i| insert(i + 1, "paragraph"))
        .collect();
    assert_eq!(run(&base, json!(many)).unwrap_err(), Refusal::Capacity);
    assert!(apply(&base, &json!({"ops": [insert(1, "paragraph")]}), &json!({})).is_err()); // no time from the owner
    // Steps cross the decoder boundary as JSON and come back unchanged.
    let applied = must(&base, json!([insert(1, "paragraph"), {"op": "text", "id": bid(1), "replace": {"find": "", "with": ""}}]).as_array().unwrap()[..1].to_vec().into());
    for step in &applied.steps {
        assert_eq!(
            &serde_json::from_value::<Step>(serde_json::to_value(step).unwrap()).unwrap(),
            step
        );
    }
}

#[test]
fn a_text_block_turns_into_a_question_asked_as_an_insert_asks_and_back() {
    // #7452: Turn into question… in the browser, one retype with the question's complete props.
    let base = must(
        &empty(),
        json!([
            {"op": "insert", "id": bid(1), "type": "paragraph", "text": "Which layout should ship?"},
            {"op": "text", "id": bid(1), "format": {"from": 0, "to": 5, "mark": "bold", "value": true}},
            insert(2, "code"),
            {"op": "insert", "id": bid(3), "type": "list", "text": &"x".repeat(201)},
        ]),
    )
    .next;
    let props =
        json!({"kind": "single", "choices": ["List", "Grid"], "description": "Both pass review."});
    let question = must(
        &base,
        json!([{"op": "retype", "id": bid(1), "type": "question", "props": props}]),
    );
    let block = &question.next[bid(1)];
    assert_eq!(block["type"], "question");
    assert_eq!(block["props"], props);
    // The same ID and characters; a question's title is plain, so the marks go.
    assert_eq!(block["text"]["s"], "Which layout should ship?");
    assert_eq!(block["text"]["marks"], json!([]));

    let refused = |ops: Value, why: Refusal| assert_eq!(run(&base, ops).unwrap_err(), why);
    // Asked as an insert asks: with its props, a description and a title that fits, never grouped.
    refused(
        json!([{"op": "retype", "id": bid(1), "type": "question"}]),
        Refusal::Invalid,
    );
    refused(
        json!([{"op": "retype", "id": bid(1), "type": "question", "props": {"kind": "short"}}]),
        Refusal::QuestionDescription,
    );
    refused(
        json!([{"op": "retype", "id": bid(1), "type": "question", "props": {"kind": "short", "description": " "}}]),
        Refusal::QuestionDescription,
    );
    refused(
        json!([{"op": "retype", "id": bid(1), "type": "question", "props": {"kind": "short", "description": "Why.", "group": bid(9)}}]),
        Refusal::QuestionGroup,
    );
    refused(
        json!([{"op": "retype", "id": bid(3), "type": "question", "props": {"kind": "short", "description": "Why."}}]),
        Refusal::QuestionTitle,
    );
    // Code holds no question, and a question is no code.
    refused(
        json!([{"op": "retype", "id": bid(2), "type": "question", "props": {"kind": "short", "description": "Why."}}]),
        Refusal::Invalid,
    );
    // Undo is the retype back, with the text block's props.
    let back = must(
        &question.next,
        json!([{"op": "retype", "id": bid(1), "type": "paragraph", "props": {}}]),
    );
    assert_eq!(back.next[bid(1)]["type"], "paragraph");
    assert_eq!(back.next[bid(1)]["props"], json!({}));
    assert_eq!(
        run(
            &question.next,
            json!([{"op": "retype", "id": bid(1), "type": "code"}])
        )
        .unwrap_err(),
        Refusal::Invalid
    );
}

#[test]
fn retype_keeps_the_id_and_text_and_sets_the_new_props_in_place() {
    let base = must(
        &empty(),
        json!([
            {"op": "insert", "id": bid(1), "type": "paragraph", "props": {"tone": "muted"}, "text": "Ship it"},
            {"op": "text", "id": bid(1), "format": {"from": 0, "to": 4, "mark": "bold", "value": true}},
            {"op": "insert", "id": bid(2), "type": "table", "props": {"columns": [{"id": "a", "name": "A"}]}},
        ]),
    )
    .next;
    let heading = must(
        &base,
        json!([{"op": "retype", "id": bid(1), "type": "heading", "props": {"level": 3}}]),
    );
    assert_eq!(heading.next[bid(1)]["type"], "heading");
    assert_eq!(heading.next[bid(1)]["props"], json!({"level": 3}));
    // The text and its marks stay; the ID is the same, so threads, mentions and numbers keep it.
    assert_eq!(heading.next[bid(1)]["text"]["marks"][0]["mark"], "bold");
    assert_eq!(
        heading.receipt["ops"][0],
        json!({"op": "retype", "id": bid(1)})
    );
    // One step: the type with the whole new props, which replace the old ones (#6742).
    assert_eq!(
        heading.steps,
        [Step::Retype {
            id: bid(1),
            block_type: "heading".into(),
            props: json!({"level": 3}).as_object().unwrap().clone(),
            text: None,
        }]
    );
    // Without props, those both types have stay: a list's indent on the to-do it becomes.
    let list = must(
        &empty(),
        json!([{"op": "insert", "id": bid(3), "type": "list", "props": {"indent": 1, "style": "number"}, "text": "a"}]),
    )
    .next;
    let todo = must(
        &list,
        json!([{"op": "retype", "id": bid(3), "type": "todo"}]),
    );
    assert_eq!(todo.next[bid(3)]["props"], json!({"indent": 1}));
    // A shared prop stays only with a value the new type allows: a callout's tone is not a
    // paragraph's, and a paragraph's `muted` is not a callout's; each turns without it.
    let toned = must(
        &empty(),
        json!([
            {"op": "insert", "id": bid(4), "type": "callout", "props": {"tone": "waiting", "heading": "Wait"}, "text": "a"},
            {"op": "insert", "id": bid(5), "type": "paragraph", "props": {"tone": "muted"}, "text": "b"},
        ]),
    )
    .next;
    let turned = must(
        &toned,
        json!([
            {"op": "retype", "id": bid(4), "type": "paragraph"},
            {"op": "retype", "id": bid(5), "type": "callout"},
        ]),
    );
    assert_eq!(turned.next[bid(4)]["props"], json!({}));
    assert_eq!(turned.next[bid(5)]["props"], json!({}));
    schema::validate(&turned.next).unwrap();
    // Into code: plain text in place of the old, so no mark comes along.
    let code = must(
        &base,
        json!([{"op": "retype", "id": bid(1), "type": "code"}]),
    );
    assert_eq!(
        code.next[bid(1)]["text"],
        json!({"s": "Ship it", "marks": []})
    );
    assert_eq!(
        code.steps,
        [Step::Retype {
            id: bid(1),
            block_type: "code".into(),
            props: Map::new(),
            text: Some("Ship it".into()),
        }]
    );
    schema::validate(&code.next).unwrap();
    // Undo is one batch: back to the paragraph with its props, then its marks on the same text.
    let back = must(
        &code.next,
        json!([
            {"op": "retype", "id": bid(1), "type": "paragraph", "props": {"tone": "muted"}},
            {"op": "text", "id": bid(1), "format": {"from": 0, "to": 4, "mark": "bold", "value": true}},
        ]),
    );
    assert_eq!(back.next[bid(1)], base[bid(1)]);
    // Only between the six text types, to another type, with that type's props, on a live block.
    for refused in [
        json!({"op": "retype", "id": bid(2), "type": "paragraph", "props": {}}),
        json!({"op": "retype", "id": bid(1), "type": "table", "props": {}}),
        json!({"op": "retype", "id": bid(1), "type": "paragraph", "props": {}}),
        json!({"op": "retype", "id": bid(1), "type": "heading", "props": {"tone": "muted"}}),
        json!({"op": "retype", "id": bid(1), "type": "heading", "props": {}, "level": 2}),
        json!({"op": "retype", "id": bid(1), "type": "heading", "props": {}, "text": "x"}),
    ] {
        assert!(run(&base, json!([refused.clone()])).is_err(), "{refused}");
    }
    let gone = must(&base, json!([{"op": "delete", "id": bid(1)}])).next;
    assert!(
        run(
            &gone,
            json!([{"op": "retype", "id": bid(1), "type": "heading", "props": {}}])
        )
        .is_err()
    );
}

#[test]
fn an_owner_write_persists_the_legacy_code_before_assigning_a_collision() {
    let original = "abcd2000-0000-4000-8000-000000000001";
    let inserted = "abcd1000-0000-4000-8000-000000000002";
    let base = json!({
        original: { "type": "heading", "parent": "root", "pos": "U",
                    "props": {"topic": true}, "text": {"s": "Legacy", "marks": []} }
    });
    let result = apply(&base, &json!({ "ops": [
        { "op": "insert", "id": inserted, "type": "heading", "props": {"topic": true}, "text": "New" }
    ] }), &json!({"timeMs": 2000})).unwrap();
    assert_eq!(result.next[original]["props"]["code"], "T-ABCD");
    assert_eq!(result.next[inserted]["props"]["code"], "T-ABCD1");
}

#[test]
fn a_question_is_asked_again_in_its_block_keeping_each_earlier_round_as_asked() {
    // #7452: `reask` keeps the round asked now under `rounds` and asks the next one in place.
    let props = json!({"kind": "single", "choices": ["List", "Grid"], "other": true,
        "description": "Both pass review."});
    let base = must(
        &empty(),
        json!([
            {"op": "insert", "id": bid(1), "type": "question", "text": "Which layout?", "props": props},
            insert(2, "paragraph"),
        ]),
    )
    .next;
    let second = must(
        &base,
        json!([{"op": "reask", "id": bid(1), "props": {"choices": ["List", "Grid", "Both"]}}]),
    )
    .next;
    let block = &second[bid(1)]["props"];
    assert_eq!(block["round"], 2);
    assert_eq!(block["choices"], json!(["List", "Grid", "Both"]));
    assert_eq!(
        block["rounds"],
        json!([{"round": 1, "title": "Which layout?", "kind": "single", "choices": ["List", "Grid"],
            "other": true, "description": "Both pass review."}])
    );
    assert_eq!(second[bid(1)]["text"]["s"], "Which layout?");
    // A new title and a short answer: the earlier round keeps its choices, the next asks none.
    let third = must(
        &second,
        json!([{"op": "reask", "id": bid(1), "text": "Why not both?",
            "props": {"kind": "short", "description": "One line is enough."}}]),
    )
    .next;
    let block = &third[bid(1)];
    assert_eq!(block["text"]["s"], "Why not both?");
    assert_eq!(block["props"]["round"], 3);
    assert!(block["props"].get("choices").is_none() && block["props"].get("other").is_none());
    assert_eq!(
        block["props"]["rounds"][1]["choices"],
        json!(["List", "Grid", "Both"])
    );
    assert_eq!(block["props"]["rounds"][1]["title"], "Which layout?");

    let refused = |base: &Value, ops: Value, why: Refusal| {
        assert_eq!(run(base, ops).unwrap_err(), why);
    };
    // Only a live question, only the keys a round asks, never a blank or long title.
    refused(
        &base,
        json!([{"op": "reask", "id": bid(2)}]),
        Refusal::Invalid,
    );
    refused(
        &base,
        json!([{"op": "reask", "id": bid(1), "props": {"agent": "someone"}}]),
        Refusal::Invalid,
    );
    refused(
        &base,
        json!([{"op": "reask", "id": bid(1), "text": " "}]),
        Refusal::Invalid,
    );
    refused(
        &base,
        json!([{"op": "reask", "id": bid(1), "text": "x".repeat(201)}]),
        Refusal::QuestionTitle,
    );
    refused(
        &base,
        json!([{"op": "reask", "id": bid(1), "props": {"description": " "}}]),
        Refusal::QuestionDescription,
    );
    // The serve writes the rounds: no insert, props or retype sets them.
    refused(
        &empty(),
        json!([{"op": "insert", "id": bid(3), "type": "question", "text": "Q",
            "props": {"kind": "short", "description": "Why.", "round": 2,
                "rounds": [{"round": 1, "title": "Q", "kind": "short"}]}}]),
        Refusal::Invalid,
    );
    refused(
        &second,
        json!([{"op": "props", "id": bid(1), "set": {"round": 3}}]),
        Refusal::Invalid,
    );
    refused(
        &second,
        json!([{"op": "props", "id": bid(1), "unset": ["rounds"]}]),
        Refusal::Invalid,
    );
    // Ten rounds at most.
    let mut asked = second;
    for _ in 3..=10 {
        asked = must(&asked, json!([{"op": "reask", "id": bid(1)}])).next;
    }
    assert_eq!(asked[bid(1)]["props"]["round"], 10);
    assert_eq!(
        asked[bid(1)]["props"]["rounds"].as_array().unwrap().len(),
        9
    );
    refused(
        &asked,
        json!([{"op": "reask", "id": bid(1)}]),
        Refusal::Invalid,
    );
}
