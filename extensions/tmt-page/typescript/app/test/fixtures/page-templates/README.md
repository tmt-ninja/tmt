# Frozen page template inputs

These six inputs preserve the authored shapes used by the seeded edit scanner and
the installed skill sample tests. They are byte-for-byte copies of the built-in
HTML templates at commit `b25244e0487375d4aa5cd58be2a52f5c8171bdf0`, before the
native cutover. The `.txt` suffix preserves exact bytes during formatting. The Go template catalog currently declares names and layouts. It
does not supply those historical HTML bodies.

To reproduce the inputs from the repository root:

```sh
source_commit=b25244e0487375d4aa5cd58be2a52f5c8171bdf0
fixtures=extensions/tmt-colab/typescript/app/test/fixtures/page-templates
for name in board compare gallery report review starter; do
  git show "$source_commit:extensions/tmt-colab/rust/tmt-colab/templates/$name.html" > "$fixtures/$name.html.txt"
done
```
