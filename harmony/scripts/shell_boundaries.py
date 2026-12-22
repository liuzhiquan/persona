"""Check ArkUI ownership and compare component mounts with the branch point.

Use the native slot inventory and its ArkTS lexer. The Git parent supplies existing
mounts, so there is no second list of feature exceptions to maintain.
"""
import argparse
from collections import Counter
from pathlib import Path
import posixpath
import sys
from typing import NamedTuple

ROOT = Path(__file__).resolve().parents[2]
ETS = 'harmony/entry/src/main/ets/'
sys.path.insert(0, str(ROOT / 'scripts/ci'))
from changed_ratchets import CheckError, Repository
from ui_governance import native_host_guard as native, slots

CATALOG = slots.local()
SURFACES = {'navigation', 'conversation-row', 'conversation-header', 'hover-deck', 'message-actions', 'conversation-tools'}
HOSTS = {path.removeprefix(ETS).removesuffix('.ets') for (path, _), roles in CATALOG.locations.items()
         if path.startswith(ETS) and any(surface in SURFACES for _, surface, _, _ in roles)}
# Composition and controller files with no independent action slots of their own.
HOSTS.update({'pages/IndexRouteHelpers', 'components/ShellOverlayHost', 'components/ConversationControllers',
              'components/ConversationVoiceHost', 'components/ConversationFallbackSlot', 'components/AssistantWelcome',
              'components/ShellNeedsYou', 'components/ConversationArchivedBanner', 'components/ConversationAsideProvenanceBanner',
              'components/ConversationDesktopWaitCard', 'components/ConversationSpaceCategoriesStrip'})

CONVERSATION = 'components/Conversation.ets'
FRAGMENT_NAME = 'ConversationTranscriptList'
FRAGMENT = 'components/' + FRAGMENT_NAME
TRANSCRIPT = FRAGMENT + '.ets'
# The fragment inherits shell restrictions and budgets, never host import privileges.
TRACKED = HOSTS | {FRAGMENT}
WIRING = Counter({('import declaration', FRAGMENT, 'named'): 1, ('import', FRAGMENT, FRAGMENT_NAME): 1,
                  ('readingPane', FRAGMENT, FRAGMENT_NAME): 1})

# Mixed files also export ordinary controls and helpers. A named import of these
# never grants access to the menu builders or the sidebar itself.
SHARED = {
    'components/RemovalActions': {'canDeleteConversationRecord', 'confirmAndDeleteAssistantConversation',
                                   'MachineRemoveSection', 'LookSheetScope'},
    'components/SidebarConversationGroups': {'sidebarGroupColor'},
    'components/WorkspacePlacementTabs': {'WorkspacePlacementTabs'},
}


class Binding(NamedTuple):
    name: str
    type_only: bool = False


def imports(source):
    """Yield declaration spans and original/local names, including re-exports."""
    w = source.words
    for i, token in enumerate(w[:-1]):
        if token not in ('import', 'export', 'require') or (i and w[i - 1] == '.'):
            continue
        j = i + 1
        names = {}
        if w[j] == '(':
            j += 1
        elif w[j][0] not in "'\"`":
            j += w[j] == 'type'
            if token == 'import' and w[j] not in ('{', '*'):
                names[w[j]] = Binding('default')
                j += 1
                j += w[j] == ','
            if w[j] == '{':
                for a, b in source.arguments(j):
                    inline_type = w[a] == 'type' and a + 1 < b and w[a + 1] != 'as'
                    names[w[b - 1]] = Binding(w[a + 1] if inline_type else w[a], inline_type)
                j = source.ends[j] + 1
            elif w[j] == '*':
                if w[j + 1:j + 2] == ['as'] and j + 2 < len(w):
                    names[w[j + 2]] = Binding('*')
                    j += 3
                else:
                    names['*'] = Binding('*')
                    j += 1
            if w[j:j + 1] != ['from']:
                continue
            j += 1
        target = native.literal(w[j:j + 1])
        if target:
            yield target, names, i, j + 1


def dependencies(path, source):
    for specifier, names, start, end in imports(source):
        if not specifier.startswith('.'):
            continue
        target = posixpath.normpath(posixpath.join(posixpath.dirname(path), specifier))
        yield target.removesuffix('.ets').removesuffix('.ts'), names, source.words[start:end]


def violations(path, source):
    owner = path.rsplit('.', 1)[0]
    for target, bindings, declaration in dependencies(path, source):
        names = {binding.name for binding in bindings.values()}
        if target == FRAGMENT and (path != CONVERSATION or declaration[:-1] != [
                'import', '{', FRAGMENT_NAME, '}', 'from'] or native.literal(declaration[-1:]) != './' + FRAGMENT_NAME):
            yield f'{path}: only Conversation may directly import the named ConversationTranscriptList fragment'
        elif owner.startswith('core/') and target.startswith(('components/', 'pages/', 'modules/', 'features/')):
            yield f'{path}: Core cannot import UI from {target}'
        elif owner not in HOSTS and target in HOSTS:
            if owner == FRAGMENT or not names or not names <= SHARED.get(target, set()):
                yield f'{path}: {target} is a shell implementation. Use a Core contract or a callback.'
        elif owner in TRACKED and target not in HOSTS and target.startswith(('pages/', 'features/', 'modules/')):
            yield f'{path}: route {target} through Core instead of importing a feature into the shell'
        elif owner in TRACKED and target in ('core/ConversationPlacements', 'core/SecondaryPlacements', 'core/UIPlacementProjection'):
            if not names or names & {'conversationHeaderLayout', 'conversationActionLayout',
                                                  'secondaryPlacementLayout', 'projectUIPlacements', 'nativePlacementActions'}:
                yield f'{path}: use ShellHosts for the owner and window placement projection'


def builder_regions(path, source):
    """Real ArkUI declarations, not calls to a builder or methods with the same spelling."""
    w = source.words
    owner = Path(path).stem
    for i, word in enumerate(w[:-2]):
        if word != 'struct' or w[i + 2] != '{':
            continue
        for j in source.direct(i + 2):
            if w[j + 1:j + 2] != ['(']:
                continue
            decorator = j - 1
            if w[decorator] in ('private', 'public', 'protected'):
                decorator -= 1
            if w[j] != 'build' and not (w[decorator - 1] == '@' and w[decorator] in ('Builder', 'LocalBuilder')):
                continue
            body = source.body(j)
            if body is not None:
                scope = w[j] if w[i + 1] == owner else f'{w[i + 1]}.{w[j]}'
                yield body + 1, source.ends[body], scope


def component_imports(path, source):
    for target, names, declaration in dependencies(path, source):
        if target.startswith(('components/', 'pages/')):
            kind = declaration[0] + (' type' if declaration[1] == 'type' else '')
            yield kind, target, names


def import_budget(kind, target, names):
    yield kind + ' declaration', target, 'named' if names else '*'
    for binding in names.values():
        yield kind + (' type' if binding.type_only else ''), target, binding.name


def component_calls(path, source, declarations):
    """Only value imports introduce local component bindings, never re-exports or type imports."""
    providers = {local: (target, binding.name) for kind, target, names in declarations if kind == 'import'
                 for local, binding in names.items() if not binding.type_only}
    split_host = path in (CONVERSATION, TRANSCRIPT)
    scopes = CATALOG.builders.get(ETS + path, set())
    regions = list(builder_regions(path, source) if split_host else native.regions(ETS + path, source, scopes))
    words = source.words
    for i, name in enumerate(words[:-1]):
        if name in providers and words[i + 1] == '(' and words[i - 1] not in ('.', 'new'):
            target, original = providers[name]
            scope = next((s for a, b, s in regions if a <= i < b), 'shell')
            yield i, ('shell' if target in HOSTS and not split_host else scope), target, original


def mounts(path, source):
    """Count calls by provider and slot, separately from declaration and symbol budgets."""
    declarations = list(component_imports(path, source))
    for kind, target, names in declarations:
        if path in (CONVERSATION, TRANSCRIPT):
            yield from import_budget(kind, target, names)
        else:
            yield 'import', target, 'named' if names else '*'
    for _, scope, target, name in component_calls(path, source, declarations):
        yield scope, target, name


def split_baselines(source):
    """Partition the original host's inventory without taking any credit from the new files."""
    host, fragment = Counter(), Counter()
    declarations = list(component_imports(CONVERSATION, source))
    excluded = {i for _, _, start, end in imports(source) for i in range(start, end)}
    moved = set()
    overlay = ('readingContent', 'components/ChatEdgeScrubOverlay', 'ChatEdgeScrubOverlay')
    for i, scope, target, name in component_calls(CONVERSATION, source, declarations):
        key = scope, target, name
        if key == overlay or (scope == 'transcriptList' and target not in HOSTS):
            fragment[key] += 1
            excluded.add(i)
            moved.add(source.words[i])
        elif key == ('transcriptList', 'components/AssistantWelcome', 'AssistantWelcome'):
            host['transcriptWelcomeSlot', target, name] += 1
        else:
            host[key] += 1

    # Declarations and moved calls are not uses in the host. A remaining call or
    # value reference keeps its binding, including aliases passed as callbacks.
    remaining = {word for i, word in enumerate(source.words) if i not in excluded}
    for kind, target, names in declarations:
        child = {local: binding for local, binding in names.items()
                 if kind == 'import' and not binding.type_only and local in moved}
        if child:
            # One original declaration may supply both files, but never two declarations in either.
            fragment.update(import_budget(kind, target, child))
            names = {local: binding for local, binding in names.items() if local not in child or local in remaining}
            if not names:
                continue
        host.update(import_budget(kind, target, names))
    return {CONVERSATION: host + WIRING, TRANSCRIPT: fragment}


def transcript_controls(source):
    # No action budget migrates with the mounts. Check even an unchanged child:
    # a shallow checkout must not grandfather a button (including dismiss-only).
    w = source.words
    for i, word in enumerate(w[:-1]):
        if (w[i + 1] in ('(', '{') and (word in native.CONTROLS or native.extra_control(word))
                and not native.in_type_position(w, i) and native.control(source, i, strict=True)[1] is None):
            yield f'{TRANSCRIPT}: keep {word} in Conversation'
    for _, kind, name, _ in native.page_actions(source, set(), strict=True):
        yield f'{TRANSCRIPT}: keep page action {kind} {name} in Conversation'
    for kind, name in native.display_edges(source):
        yield f'{TRANSCRIPT}: keep shell display rule {kind} {name} in Conversation'
    for _, kind, name, _ in native.actions(ETS + TRANSCRIPT, source, 0, len(w), 'fragment', strict=True):
        yield f'{TRANSCRIPT}: keep shell action {kind} {name} in Conversation'


def check(files, before):
    split = TRANSCRIPT in files and TRANSCRIPT not in before
    baselines = {}
    if split:
        if CONVERSATION not in before:
            yield f'{TRANSCRIPT}: missing original Conversation for split comparison'
        old = native.Source(before.get(CONVERSATION, ''), 'ets')
        baselines = split_baselines(old)
    if TRANSCRIPT in files and CONVERSATION not in files:
        yield f'{TRANSCRIPT}: missing Conversation host'
    if TRANSCRIPT in before and TRANSCRIPT not in files:
        yield f'{TRANSCRIPT}: missing governed fragment'
    for path, text in files.items():
        source = native.Source(text, path.rsplit('.', 1)[1])
        yield from violations(path, source)
        if path == TRANSCRIPT:
            yield from transcript_controls(source)
        if path.removesuffix('.ets') not in TRACKED:
            continue
        current = Counter(mounts(path, source))
        if path == CONVERSATION:
            wiring = Counter({key: count for key, count in current.items() if key[1] == FRAGMENT})
            if wiring != (WIRING if TRANSCRIPT in files else Counter()):
                yield f'{path}: expected one direct ConversationTranscriptList import and one mount in readingPane with its fragment'
            if TRANSCRIPT in files:
                for start, end, scope in builder_regions(path, source):
                    if scope == 'readingPane':
                        for _, kind, name, _ in native.actions(ETS + path, source, start, end, scope, strict=True):
                            yield f'{path}: readingPane wires the fragment, not a shell action {kind} {name}'
        if path not in baselines and text == before.get(path):
            continue
        if path in baselines:
            expected = baselines[path]
            for scope, target, name in expected - current:
                yield f'{path}: split loses {target}.{name} in {scope}'
        else:
            expected = Counter(mounts(path, native.Source(before.get(path, ''), 'ets')))
        for scope, target, name in current - expected:
            yield f'{path}: new {target}.{name} in {scope}. Supply shell entries through Core.'
        full = ETS + path
        yield from native.compare({full: before.get(path, '')}, {full: text}, CATALOG,
                                  moved=(full,) if split and path == CONVERSATION else ())


def comparison_base(repo, base):
    # A depth-one checkout can have origin/main but no reachable common ancestor.
    try:
        return repo.merge_base(base or 'origin/main', 'HEAD')
    except CheckError:
        if base or repo.run(['rev-parse', '--is-shallow-repository']).strip() != b'true':
            raise
        print('Shallow checkout: checking imports and local mounts against HEAD', file=sys.stderr)
        return 'HEAD'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--base', help='Compare mounts from the merge base with this ref (default origin/main)')
    args = parser.parse_args()
    repo = Repository(ROOT)
    base = comparison_base(repo, args.base)
    parent = repo.blobs(base, [ETS + name + '.ets' for name in TRACKED])
    before = {path.removeprefix(ETS): data.decode() for path, data in parent.items()}
    root = ROOT / ETS
    files = {path.relative_to(root).as_posix(): path.read_text(encoding='utf-8')
             for path in root.rglob('*') if path.suffix in ('.ets', '.ts')}
    failures = list(check(files, before))
    for error in failures:
        print(error, file=sys.stderr)
    print(f'ArkUI shell boundaries: {len(files)} files, {len(failures)} violations')
    return int(bool(failures))


if __name__ == '__main__':
    sys.exit(main())
