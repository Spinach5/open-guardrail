"""Native release targets and filenames shared by packaging and assembly."""
import json
from pathlib import Path
import re
import sys

TARGETS = tuple(json.loads(Path(__file__).with_name('native-platforms.json').read_text()))
if (not TARGETS or len(set(TARGETS)) != len(TARGETS)
        or any(not re.fullmatch(r'[a-z0-9]+-[a-z0-9]+', key) for key in TARGETS)):
    raise ValueError('Invalid or duplicate native release target')


def archive_name(version, target):
    return f'open-guardrail-{version}-{target}.tar.gz'


if __name__ == '__main__':
    platforms = {key.replace('-', '/'): key for key in TARGETS}
    if len(sys.argv) == 1:
        print(*platforms)
    else:
        version, *requested = sys.argv[1:]
        # Validate the entire selection before the shell starts any build.
        selected = requested or platforms
        for platform in selected:
            if platform not in platforms:
                sys.exit(f'Unsupported package platform: {platform}')
        for platform in selected:
            archive = archive_name(version, platforms[platform])
            print(platform, archive.removesuffix('.tar.gz'), sep=':')
