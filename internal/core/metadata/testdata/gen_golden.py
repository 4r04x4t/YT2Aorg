"""Generate golden metadata files by running tubeup's real code.

Usage (from any directory):

    python3 -I internal/core/metadata/testdata/gen_golden.py <path-to-tubeup-checkout>

For every input fixture <name>.json in this directory (golden files excluded)
it writes <name>.golden.json holding:

    {"identifier": get_itemname(info),
     "metadata":   TubeUp.create_archive_org_metadata_from_youtubedl_meta(info)}

tubeup imports `internetarchive` and `yt_dlp`; both are replaced by empty stub
modules, since the functions used here never touch them. The current date that
tubeup uses for videos without upload_date is pinned to FIXED_TODAY so the
output is reproducible; the Go test passes the same date as BuildOptions.Today.
"""
import json
import os
import sys
import time
import types

FIXED_TODAY = (2026, 1, 2)


def stub_modules():
    ia = types.ModuleType('internetarchive')
    ia_config = types.ModuleType('internetarchive.config')
    ia_config.parse_config_file = lambda *a, **k: None
    ia.config = ia_config
    ytdlp = types.ModuleType('yt_dlp')
    ytdlp.YoutubeDL = object
    sys.modules['internetarchive'] = ia
    sys.modules['internetarchive.config'] = ia_config
    sys.modules['yt_dlp'] = ytdlp


def main():
    if len(sys.argv) != 2:
        sys.exit('usage: gen_golden.py <path-to-tubeup-checkout>')
    sys.path.insert(0, os.path.abspath(sys.argv[1]))
    stub_modules()

    from tubeup import TubeUp as tubeup_module
    from tubeup.utils import get_itemname

    fixed = time.struct_time(FIXED_TODAY + (0, 0, 0, 0, 1, -1))
    tubeup_module.time = types.SimpleNamespace(strftime=lambda fmt: time.strftime(fmt, fixed))

    here = os.path.dirname(os.path.abspath(__file__))
    for name in sorted(os.listdir(here)):
        if not name.endswith('.json') or name.endswith('.golden.json'):
            continue
        with open(os.path.join(here, name), encoding='utf-8') as f:
            info = json.load(f)
        golden = {
            'identifier': get_itemname(info),
            'metadata': tubeup_module.TubeUp.create_archive_org_metadata_from_youtubedl_meta(info),
        }
        out = os.path.join(here, name[:-len('.json')] + '.golden.json')
        with open(out, 'w', encoding='utf-8') as f:
            json.dump(golden, f, ensure_ascii=False, indent=2, sort_keys=True)
            f.write('\n')
        print('wrote', os.path.basename(out))


if __name__ == '__main__':
    main()
