"""A reference for the declaration merge of package decl, written apart
from it (design 28, R1): its own reading of the units, the conflict states
with their generations, sets by element, and the reserved member. It
checks its own folds are order-free and grouping-free, then writes
cases.jsonl: base, two sides and the merge this reference makes, one case a
line, which the Go merge must make too.

Usage: python reference.py [count]   (writes cases.jsonl beside this file)
"""
import itertools
import json
import os
import random
import sys

RESERVED = "$ruki"
SETTINGS_SETS = {
    "permissions": {"allow", "deny", "ask", "additionalDirectories"},
    "autoMode": {"allow", "soft_deny", "hard_deny", "environment"},
}
SETTINGS_MAPS = {"enabledPlugins", "extraKnownMarketplaces", "modelSettings", "env", "hooks"}
ABSENT = None


def kind_of(path):
    p = path.split("/")
    if p == ["shared", "settings.json"]:
        return "layer"
    if len(p) == 3 and p[0] == "profiles" and p[2] in ("settings.json", "local.json"):
        return "layer"
    if len(p) == 4 and p[0] == "machines" and p[3] in ("settings.json", "local.json"):
        return "layer"
    if len(p) == 3 and p[0] == "profiles" and p[2] == "profile.json":
        return "profile"
    return "plain"


def esc(s):
    return s.replace("~", "~0").replace("/", "~1")


def unesc(ptr):
    return [t.replace("~1", "/").replace("~0", "~") for t in ptr[1:].split("/")]


EMPTIED = object()  # what is left of an empty list or object: nothing


def pruned(x):
    """x without empty lists or objects anywhere; EMPTIED when x is left
    empty. A null is a value, kept."""
    if isinstance(x, dict):
        out = {}
        for k, v in x.items():
            v = pruned(v)
            if v is not EMPTIED:
                out[k] = v
        return out if out else EMPTIED
    if isinstance(x, list):
        out = [p for p in (pruned(v) for v in x) if p is not EMPTIED]
        return out if out else EMPTIED
    return x


def canon(x):
    """A value's canonical text; ABSENT when nothing is left of it."""
    x = pruned(x)
    if x is EMPTIED:
        return ABSENT
    return json.dumps(x, sort_keys=True, ensure_ascii=False, separators=(",", ":"))


def entry(value):
    return '{"absent":true}' if value is ABSENT else '{"value":' + value + "}"


def entry_value(e):
    d = json.loads(e)
    return ABSENT if d.get("absent") else canon(d["value"])


# A unit's state: ("A", value, gen) agreed, or ("C", frozenset of entries, gen).
NONE = ("A", ABSENT, 0)


def entries(s):
    return {entry(s[1])} if s[0] == "A" else set(s[1])


def merge_unit(a, b, o):
    if a == b:
        return a
    if a == o:
        return b
    if b == o:
        return a
    vals = entries(a) | entries(b)
    gen = max(a[2], b[2])
    if len(vals) == 1:
        return ("A", entry_value(next(iter(vals))), gen)
    return ("C", frozenset(vals), gen)


def split(path, doc):
    """A document taken apart: units, sets (pointer to frozenset), removed."""
    units, sets, removed = {}, {}, set()
    if doc is None:
        return units, sets, frozenset(removed)
    k = kind_of(path)
    for name, v in doc.items():
        if name == RESERVED:
            continue
        ptr = "/" + esc(name)
        if k == "layer" and name in SETTINGS_SETS:
            for m, mv in v.items():
                if m in SETTINGS_SETS[name]:
                    sets[ptr + "/" + esc(m)] = frozenset(mv)
                else:
                    units[ptr + "/" + esc(m)] = ("A", canon(mv), 0)
        elif (k == "layer" and name in SETTINGS_MAPS) or (k == "profile" and name == "links"):
            for e, ev in v.items():
                units[ptr + "/" + esc(e)] = ("A", canon(ev), 0)
        elif k == "profile" and name == "shared":
            sets[ptr] = frozenset(v)
        else:
            units[ptr] = ("A", canon(v), 0)
    r = doc.get(RESERVED, {})
    for ptr, c in r.get("conflicts", {}).items():
        units[ptr] = ("C", frozenset(json.dumps(e, sort_keys=True, ensure_ascii=False, separators=(",", ":"))
                                      for e in c["values"]), c["generation"])
    for ptr, g in r.get("generations", {}).items():
        units[ptr] = ("A", units.get(ptr, NONE)[1], g)
    removed = frozenset(r.get("removed", []))
    units = {p: s for p, s in units.items() if s != NONE}
    return units, sets, removed


def join(units, sets, removed):
    """A document from its parts, as the reference writes it."""
    doc, conflicts, gens = {}, {}, {}
    for ptr, s in units.items():
        if s[0] == "C":
            conflicts[ptr] = {"generation": s[2], "values": [json.loads(e) for e in sorted(s[1])]}
            continue
        if s[2] > 0:
            gens[ptr] = s[2]
        if s[1] is not ABSENT:
            parts = unesc(ptr)
            if len(parts) == 1:
                doc[parts[0]] = json.loads(s[1])
            else:
                doc.setdefault(parts[0], {})[parts[1]] = json.loads(s[1])
    for ptr, elements in sets.items():
        parts = unesc(ptr)
        if len(parts) == 1:
            doc[parts[0]] = sorted(elements)
        else:
            doc.setdefault(parts[0], {})[parts[1]] = sorted(elements)
    r = {}
    if conflicts:
        r["conflicts"] = conflicts
    if gens:
        r["generations"] = gens
    if removed:
        r["removed"] = sorted(removed)
    if r:
        doc[RESERVED] = r
    doc = pruned(doc)
    return {} if doc is EMPTIED else doc


def merge(path, base, a, b):
    ua, sa, ra = split(path, a)
    ub, sb, rb = split(path, b)
    uo, so, ro = split(path, base)
    units = {}
    for ptr in set(ua) | set(ub) | set(uo):
        s = merge_unit(ua.get(ptr, NONE), ub.get(ptr, NONE), uo.get(ptr, NONE))
        if s != NONE:
            units[ptr] = s
    sets = {}
    for ptr in set(sa) | set(sb) | set(so):
        ea, eb, eo = sa.get(ptr, frozenset()), sb.get(ptr, frozenset()), so.get(ptr, frozenset())
        keep = set()
        for e in ea | eb | eo:
            x, y, z = e in ea, e in eb, e in eo
            if (x if (x == y or y == z) else y):
                keep.add(e)
        sets[ptr] = frozenset(keep)
    removed = set()
    for p in ra | rb | ro:
        x, y, z = p in ra, p in rb, p in ro
        if x if (x == y or y == z) else y:
            removed.add(p)
    return join(units, sets, frozenset(removed))


# Random declarations and edits, over the settings layer's shapes and plain
# files'.
VALUES = [ABSENT, '"opus"', '"sonnet"', "1", "1.5", "true", "null", '"été"', '"<a&b>"', '{"a":1}',
          '{"a":null}', '[1,2]', '[null,1]']
RULES = ["Bash(ls)", "Bash(git status)", "Read(//c/x/**)", "WebFetch(domain:a.b)", "Edit(src/**)"]
PATHS = ["profiles/default/settings.json", "profiles/work/local.json", "shared/settings.json",
         "machines/0a1b/work/settings.json", "machines/0a1b/work/local.json", "profiles/work/profile.json",
         "profiles/work/mcp.json", "machines/0a1b/profiles.json"]


def unit_pointers(path):
    k = kind_of(path)
    if k == "layer":
        return ["/model", "/language", "/permissions/defaultMode", "/env/A", "/env/B~1C", "/enabledPlugins/p@m"]
    if k == "profile":
        return ["/folder", "/launcher", "/links/agents"]
    return ["/one", "/two", "/three"]


def set_pointers(path):
    k = kind_of(path)
    if k == "layer":
        return ["/permissions/allow", "/permissions/deny", "/autoMode/environment"]
    if k == "profile":
        return ["/shared"]
    return []


def random_doc(rng, path):
    units = {}
    for ptr in unit_pointers(path):
        r = rng.random()
        if r < 0.15:
            vals = frozenset(entry(v) for v in rng.sample(VALUES, rng.randint(2, 3)))
            units[ptr] = ("C", vals, rng.randint(0, 2))
        elif r < 0.8:
            units[ptr] = ("A", rng.choice(VALUES), rng.choice([0, 0, 1, 2]))
    units = {p: s for p, s in units.items() if s != NONE}
    sets = {p: frozenset(rng.sample(RULES, rng.randint(0, 3))) for p in set_pointers(path)}
    removed = frozenset(rng.sample(["/env/Z", "/permissions/allow/Bash(x)"], rng.randint(0, 1)))
    return join(units, sets, removed)


def random_edit(rng, path, doc):
    """One edit a machine makes: change an agreed unit (same generation),
    resolve a conflicted one (the next generation), add or drop a rule, a
    removal."""
    units, sets, removed = split(path, doc)
    units, sets, removed = dict(units), dict(sets), set(removed)
    for _ in range(rng.randint(1, 3)):
        what = rng.random()
        if what < 0.55:
            ptr = rng.choice(unit_pointers(path))
            s = units.get(ptr, NONE)
            if s[0] == "C":
                choice = rng.choice(sorted(s[1]) + [entry(rng.choice(VALUES))])
                units[ptr] = ("A", entry_value(choice), s[2] + 1)
            else:
                units[ptr] = ("A", rng.choice(VALUES), s[2])
        elif what < 0.9 and set_pointers(path):
            ptr = rng.choice(set_pointers(path))
            e = set(sets.get(ptr, frozenset()))
            e ^= {rng.choice(RULES)}
            sets[ptr] = frozenset(e)
        else:
            removed ^= {rng.choice(["/env/Z", "/permissions/allow/Bash(x)", "/links/x"])}
        units = {p: s for p, s in units.items() if s != NONE}
    return join(units, sets, frozenset(removed))


def groupings(items):
    """Every way to fold items, as trees, in every order."""
    if len(items) == 1:
        yield items[0]
        return
    for i in range(1, len(items)):
        for left in groupings(items[:i]):
            for right in groupings(items[i:]):
                yield (left, right)


def fold(path, tree, base):
    if not isinstance(tree, tuple):
        return tree
    return merge(path, base, fold(path, tree[0], base), fold(path, tree[1], base))


def check_order_free(rng, trials):
    for t in range(trials):
        path = rng.choice(PATHS)
        base = random_doc(rng, path)
        sides = []
        for _ in range(rng.randint(2, 4)):
            s = base
            for _ in range(rng.randint(1, 2)):
                s = random_edit(rng, path, s)
            sides.append(s)
        results = set()
        for order in itertools.permutations(sides):
            for tree in groupings(list(order)):
                results.add(json.dumps(fold(path, tree, base), sort_keys=True))
        if len(results) != 1:
            raise SystemExit("not order-free, trial %d, %s: %d results" % (t, path, len(results)))


def main():
    count = int(sys.argv[1]) if len(sys.argv) > 1 else 400
    rng = random.Random(14)
    check_order_free(rng, 300)
    cases = []
    for _ in range(count):
        path = rng.choice(PATHS)
        base = None if rng.random() < 0.1 else random_doc(rng, path)
        a = random_edit(rng, path, base if base is not None else {})
        b = random_edit(rng, path, base if base is not None else {})
        cases.append({"path": path, "base": base, "a": a, "b": b, "want": merge(path, base, a, b)})
    out = os.path.join(os.path.dirname(os.path.abspath(__file__)), "cases.jsonl")
    with open(out, "w", encoding="utf-8", newline="\n") as f:
        for c in cases:
            f.write(json.dumps(c, sort_keys=True, ensure_ascii=False, separators=(",", ":")) + "\n")
    print("order-free in 300 trials; %d cases written" % len(cases))


if __name__ == "__main__":
    main()
