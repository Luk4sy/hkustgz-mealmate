"""Check inline Markdown file links and fenced JSON in tracked documents.

Deliberately not a full Markdown validator: reference links, heading anchors,
remote URL availability and deeply nested/escaped link syntax are out of scope.
"""
import json
import re
import subprocess
from pathlib import Path
from urllib.parse import unquote, urlsplit

LINK = re.compile(r'!?\[[^\]\n]*\]\(\s*(<[^>]+>|(?:[^\s()]|\([^()]*\))+)'
                  r'(?:\s+"[^"\n]*")?\s*\)')
FENCE = re.compile(r'^\s{0,3}(`{3,}|~{3,})(.*)$')


def check_document(path: Path) -> list[str]:
    errors = []
    fence = None
    language = ''
    body = []
    start = 0
    for number, line in enumerate(path.read_text(encoding='utf-8').splitlines(), 1):
        marker = FENCE.match(line)
        if fence is not None:
            if (marker and marker[1][0] == fence[0]
                    and len(marker[1]) >= len(fence) and not marker[2].strip()):
                if language == 'json':
                    try:
                        json.loads('\n'.join(body))
                    except ValueError as error:
                        errors.append(f'{path}:{start}: invalid JSON: {error}')
                fence = None
                body = []
            else:
                body.append(line)
            continue
        if marker:
            fence = marker[1]
            language = marker[2].strip().lower()
            start = number
            continue
        line = re.sub(r'(`+).*?\1', '', line)
        for link in LINK.finditer(line):
            destination = link[1].strip('<>')
            parsed = urlsplit(destination)
            if parsed.scheme or parsed.netloc or not parsed.path:
                continue
            target = path.parent / unquote(parsed.path)
            if not target.exists():
                errors.append(f'{path}:{number}: missing file: {destination}')
    if fence is not None:
        errors.append(f'{path}:{start}: unclosed code fence')
    return errors


def main() -> int:
    root = Path(subprocess.check_output(
        ['git', 'rev-parse', '--show-toplevel'], text=True).strip())
    tracked = subprocess.check_output(['git', 'ls-files', '-z'], cwd=root).decode('utf-8')
    documents = [root / name for name in tracked.split('\0') if name.endswith('.md')]
    errors = []
    for document in documents:
        try:
            errors.extend(check_document(document))
        except (OSError, UnicodeError, ValueError) as error:
            errors.append(f'{document}: {error}')
    for error in errors:
        print(error)
    print(f'Checked {len(documents)} Markdown files; {len(errors)} error(s).')
    return 1 if errors else 0


if __name__ == '__main__':
    raise SystemExit(main())
