## Findings

Ranked by severity. File and line are of `abd00d3`.

### TR-01 (HIGH) the fix is not monotone: a text that `05575d4` redacted leaks, because the new evidence credits an `IDENTIFIED BY` clause that runs over the start of a `PASSWORD` clause and the edit assembly drops the second edit

`internal/ai/redact.go:265` (the new evidence of the `IDENTIFIED BY` clause), `:54` (`passwordValue`: its escape-aware alternatives `'(?:[^'\\\n]|\\.){4,200}'` and `"(?:[^"\\\n]|\\.){4,200}"` read a backslash before a quote as an escaped quote and run on to the next quote;
its bare alternative takes the word `password` as a value), `:278-290` (the edits are sorted by their start and `if e[0] < at { continue }` drops every edit that *starts* inside the one before it, whether or not it also *ends* inside it).
The facts, item 3: "Monotone by construction: the change only adds redaction ... it removes none that `05575d4` has." Executed (`TestRCMonotoneRepro`, `TestRCOverlap`; `<U>` is a generated word of letters, `<T>` a generated value of letters and digits or with a symbol, 12 characters; the cell is `A B C` for `<T>`):

| text | `<T>` A B C | `<U>` A B C |
|---|---|---|
| `create user a identified by '<U>\' password '<T>';` | `L . L` | `. L .` |
| `create user bob with the manager's rights identified by '<U>\' password '<T>';` | `L . L` | `. L .` |
| `create user a identified by "<U>\" password "<T>";` | `L . L` | `. L .` |
| `create user x with the manager's rights identified by password '<T>';` | `L . L` | |
| `create user x identified by password '<T>';` (a visible `;`) | `L L L` | |
| `CREATE USER a IDENTIFIED BY '<U>\' PASSWORD '<T>';` (capitals) | `L L L` | `. . .` |

The output of C for the first row is `create user a [REDACTED:password_arg]<T>';`: the marker covers `identified by '<U>\' password '` and the value that follows is complete. Why: the escape-aware literal of the first clause ends at the opening quote of the second literal; in B that clause
has no evidence (the `;` is hidden by the quote parity, letters only, no capitals), so only the `PASSWORD` edit exists and its digit credits it; in C the `;` after the clause credits the first edit, the second edit starts inside the first and is dropped. The same happens in the fourth row
with the bare word `password` as the value of `IDENTIFIED BY` (`ends` is true because a quote follows, the hidden `;` is the new evidence). A 40-hex MySQL hash after `IDENTIFIED BY PASSWORD` is saved by the generic `longHex` rule (executed, `TestRCHashForm`: redacted by all three); any other value is not.
The generator finds it unaided: 41 of 155,850 secrets in 100,000 texts (`recheck/run1`) and 18 of 62,394 in 40,000 (`recheck/run3`), all of the one mechanism (an `IDENTIFIED BY` literal that ends in a backslash or the bare word `password`, then a `PASSWORD` literal with a digit or a symbol within 200 bytes);
in the same texts `count(C) < count(B)` once and "B changed, C unchanged" never. The last two rows show that the defect itself is older (the capitals evidence of `05575d4` and the visible `;` already drop the second edit); the fix widens its reach to every hidden `;` and falsifies the sentence of the facts.
Impact: a credential with a digit or a symbol that the previous tree redacted reaches the provider request. The trigger is exotic (a literal that ends in a backslash, or `IDENTIFIED BY PASSWORD '<value>'`, in a statement whose `;` a quote hides), which is why this is HIGH by the brief's rule ("any text that `05575d4` redacted
and the fix leaks") and not a sign that the fix fails in general; the owner's rule is that the change must not remove a redaction.
Fix direction: assemble the union: where an edit starts inside the one before it and ends after it, extend the marker already written (`at = max(at, e[1])`, no second marker) instead of dropping the edit. Positive control: POSCTL. Add the first and fourth rows to `redact_prose_test.go` and the overlap to the property.

### TR-02 (MEDIUM) ordinary text destroyed by the fix that `f33a0b5` and `05575d4` kept: the evidence is not "what `f33a0b5` read and no more"

`internal/ai/redact.go:271` (`terminated || semicolonFollows(span, loc[1])`), `:265` (`terminated || lastSemicolon >= loc[1]`), `:249-255` (the nearest head). The facts: the shipped form "restores what `f33a0b5` read and no more: ... a `PASSWORD` literal only directly after the name and the option words of the statement"; TH-02:
"the fix does NOT widen it (see the P table)". The `PASSWORD` evidence is any literal after a `CREATE` or `ALTER` head, at any distance from it, whose next non-blank character is a `;` (`f33a0b5` read it only after the name and the option words, within 1,000 bytes);
the `IDENTIFIED BY` evidence is any `;` after the clause in a span that one odd quote makes as long as the text (`f33a0b5`: the first visible `;`, the next head, 1,000 bytes). The integrator's P1, P4 and P5 put one word between the label and the `;`; with the `;` directly after the label
the same sentences are destroyed. Executed (`TestRCOrdinaryPrice`, 16 ordinary words per template: `hint confirm label reset strength optional forgot visible hidden toggle masked email address employee number display name required`; destroyed of 16, A / B / C):

| id | text (`<w>` an ordinary word) | A | B | C |
|---|---|---|---|---|
| P1, P4, P5 | `Create user profiles for the manager's team so that each user sees a password '<w>' field; add a link under it.` and the two others of the facts | 0 | 0 | 0 |
| Q1 | `Create user profiles for the manager's team so that each user sees a password '<w>'; add a link under it.` | 0 | 0 | **16** |
| Q3 | `Create user form for the manager's team with fields: username 'Name'; password '<w>'; role 'Role'.` | 0 | 0 | **16** |
| Q4, Q5 | the sentences of P4 and P5 with the `;` directly after the label | 0 | 0 | **16**, **16** |
| Q6 | `Create login screen for the manager's team: email 'Email'; password '<w>'; remember me.` | 0 | 0 | **16** |
| Q14 | `Create user profiles for the manager's team.` + 1,200 bytes of prose + `Show a password '<w>'; keep it.` | 0 | 0 | **16** |
| Q13 | the same with `Each row is identified by '<w>'; keep it.` (A reads 1,000 bytes) | 0 | 0 | **16** |
| Q9 | `Create user records, for the manager's team, identified by email "<w>"; add more.` (the bare word `email` is taken as the value: **the blind `;` evidence reaching a bare word that a quote follows**) | 0 | 0 | **16** |
| Q17, Q21 | the label in double quotes, a list of fields with `;` between | 0 | 0 | **16**, **16** |
| Q19 | `We create user accounts nightly. CREATE USER SCREEN SHOWN WITH A PASSWORD '<w>' FIELD.` (the nearest head in capitals; with no prose before it B destroys too) | 0 | 0 | **16** |
| P2, Q1b | the sentence of P1 without the apostrophe (the TH-02 class) | 0 | 16 | 16 |
| P6, P8, Q8, Q22 | `IDENTIFIED BY '<w>'` with a head word, an apostrophe and a `;` after it (the facts' (d)) | 16 | 0 | 16 |
| Q10, Q11 | a shouted label after a lower case head word of the prose | 16 | 0 | 16 |

A mixture of 100,000 sentences of my own (`TestRCOrdinaryMixture`: 20 head sentences, 15 label sentences with a quoted word after `password` or `identified by`, 8 glues, 9 tails, in three orders): destroyed A 8,684, B 11,945, C 15,366; **destroyed by C and by neither A nor B: 1,865**; restored (A and C, not B) 1,556; destroyed by B and kept by C: 0. The numbers describe my
templates, not the world; they show which shapes (the ones above) and that no text is lost in the other direction. The repository's own prose cannot see it (the corpora below are identical except two lines of ADR104): none of its lines holds a head word, an odd quote, a quoted label after `password` or `identified by` and a `;` together.
Impact: the request text of an application builder (a login or user-management feature: "create user", "create role", "grant", a possessive, a quoted field label) loses the word and the keyword to a marker. The context is rare, the loss is total for the sentence's label, and the principle that the integrator measured and chose
(P1, P4, P5 kept) fails one word away from the measured sentences. Ranked MEDIUM, not LOW, because the facts say the opposite and the owner's rule is built on that sentence.
Fix direction: for a `PASSWORD` literal require what `f33a0b5` required (the name and the option words before it) when `terminated` is false, as the closed list of `sqlRolePassword` did; for `IDENTIFIED BY` bound the reach of the blind `;` (the first visible `;` of the text after the head, as `f33a0b5` did) instead of the last `;` of the span;
or decide the quote parity again (TR-03) so that fewer spans are swallowed.

### TR-03 (MEDIUM) residual (b) is wider than the facts say: the same leak for a quoted identifier in a JSON, Python or shell string, the contexts of TH-01 rows 5 to 7

Facts, residual (b): "an apostrophe in a role name with options after `PASSWORD`". The cause is any quote that hides the `;` and an option after the literal (`semicolonFollows` wants the `;` next). Executed (`TestRCPasswordGrid`: `alter role <name> with password '<S>'` + what follows, in five shapes of `<S>`
(letters, lower, upper, two words and a hyphen, one punctuation mark), 12 characters; the cell is the number of the five shapes that each version redacts, `A|B|C`; a `*` marks C below A):

| statement | `;` next | `valid until 'infinity';` | `connection limit 5;` | `nosuperuser;` | `in role readers;` |
|---|---|---|---|---|---|
| plain text, name `app` | 5\|5\|5 | 5\|5\|5 | 5\|5\|5 | 5\|5\|5 | 5\|5\|5 |
| plain text, name `o'brien` (the facts' (b)) | 5\|0\|5 | 5\|0\|0* | 5\|0\|0* | 5\|0\|0* | 5\|0\|0* |
| `psql -c "..."`, `{"sql": "..."}`, `cur.execute("...")` with the name `"app"` (written with escaped quotes) | 5\|0\|5 | 5\|0\|0* | 5\|0\|0* | 5\|0\|0* | 5\|0\|0* |
| the same with the name `app` | 5\|5\|5 | 5\|5\|5 | 5\|5\|5 | 5\|5\|5 | 5\|5\|5 |

so `psql -c "alter role \"app\" with password '<S>' valid until 'infinity';"` (PostgreSQL's own documentation example with `VALID UNTIL`, in the string that TH-01 called the likeliest way to meet the defect) is redacted by `f33a0b5` and leaks now, for every shape of letters. Two more shapes of the same family: text after the literal that holds a
quote and then the `;` (`... password '<S>' and the owner's note;`, `... password '<S>' -- rotate the app's key;`) and a `;` only inside a later quoted literal (`... password '<S>' comment 'a;b';`). In the generator (`recheck/run3`, 40,000 texts, 62,394 secrets): 4,441 secrets redacted by `f33a0b5` and leaked by C; under my predicates
(how I drew them is in the appendix) 4,190 fall in classes that item 16 a or the facts' residuals name (quoted letters in lower case SQL with neither a `;` nor a closing quote after the literal; a bare word with a closing quote; a literal that ends in a backslash; the apostrophe in a role name) and **251 do not**: PASSWORD-literal family above FAMILY_PW, a literal with a backslash before a
quote that swallows the next clause FAMILY_BS, other FAMILY_OTHER. (The 25,284 that `05575d4` had lost fall to 10,992 in `recheck/run1`: the fix closes 57%.)
Impact: letters-only passwords ("changeme") in embedded SQL with a quoted identifier and an option after the password; the owner's rule counts a form that `f33a0b5` redacted and the tree leaks, not named in the residual list, as MEDIUM.
Fix direction: the integrator rejected two ways to close (b) because they break decided keeps; a third has not been tried: let the statement scan treat a backslash before a quote *outside* a quoted literal as an escape of that quote (what a JSON, Python or shell string does), so the escaped identifier quotes of rows 5 to 7 open no quote and the `;` stays visible
(untested here; the apostrophe of a role name stays a residual). At least say in item 16 a that the family exists and in which contexts.
