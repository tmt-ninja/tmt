"""Compare drivers.models on the main-derived Rust and nativecompat Go binaries."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

binaries = [Path(argument).resolve(strict=True) for argument in sys.argv[1:]]
assert len(binaries) == 2
private_tmp = '/private/tmp' if Path('/private/tmp').is_dir() else None
cache_limit = 1024 * 1024
valid = b'{"models":[{"slug":"z-last","visibility":"list","unused":"private-marker"},' \
        b'{"slug":"hidden","visibility":"hide"},{"slug":"a-first","visibility":"list"},' \
        b'{"slug":"z-last","visibility":"list"},{"slug":"","visibility":"list"},' \
        b'{"slug":"unspecified"},{"slug":"null","visibility":null}]}'

with tempfile.TemporaryDirectory(prefix='g2models.', dir=private_tmp) as directory:
    world = Path(directory)
    home = world / 'home'
    mux = world / 'mux'
    codex = world / 'codex'
    for folder in (home / '.codex', mux, codex):
        folder.mkdir(parents=True, mode=0o700)
    cache = codex / 'models_cache.json'
    state = world / 'state'
    env = dict(HOME=str(home), TMT_HOME=str(state), TMUX_TMPDIR=str(mux),
               XDG_CONFIG_HOME=str(world / 'xdg'), CODEX_HOME=str(codex),
               PATH='/usr/bin:/bin', GOMAXPROCS='3')
    count = 0

    def both(expected_status=0, env_override=None, cwd=world, **fields):
        global count
        body = dict(version=1, operation='drivers.models', input={})
        body.update(fields)
        results = []
        for binary in binaries:
            proc = subprocess.run([str(binary), 'api'], cwd=cwd,
                                  env=env | (env_override or {}), text=True,
                                  input=json.dumps(body), timeout=8, capture_output=True)
            assert not proc.stderr, proc.stderr
            assert 'private-marker' not in proc.stdout
            results.append((proc.returncode, json.loads(proc.stdout)))
        assert results[0] == results[1] and results[0][0] == expected_status, results
        assert not state.exists() or not any(state.iterdir()), list(state.iterdir())
        count += 1
        return results[0][1]

    fallback = both()
    assert [item['driver'] for item in fallback['drivers']] == ['agy', 'claude', 'codex', 'pi']
    for entry in (fallback['drivers'][0], fallback['drivers'][3]):
        assert entry['source'] == 'fallback' and entry['models'] == entry['efforts'] == []
    cache.write_bytes(valid)
    provider = both()
    assert provider['drivers'][2] == dict(driver='codex', source='provider',
                                         models=['z-last', 'a-first'],
                                         efforts=fallback['drivers'][2]['efforts'])
    assert cache.read_bytes() == valid
    # Native needs traversal of the Codex home, without directory listing.
    codex.chmod(0o300)
    try:
        assert both() == provider
    finally:
        codex.chmod(0o700)
    assert both(env_override={'CODEX_HOME': 'codex'}) == provider
    cwd = world / 'physical' / 'cwd'
    cwd.mkdir(parents=True)
    alias = world / 'alias'
    alias.symlink_to(cwd, target_is_directory=True)
    (cwd.parent / 'native-only').symlink_to(codex, target_is_directory=True)
    assert both(cwd=cwd, env_override={'CODEX_HOME': '../native-only', 'PWD': str(alias)}) == provider
    default_cache = home / '.codex' / cache.name
    default_cache.write_bytes(valid)
    assert both(env_override={'CODEX_HOME': ''}) == provider
    assert default_cache.read_bytes() == valid
    cache.write_bytes(valid.ljust(cache_limit))
    assert both() == provider
    cache.write_bytes(b'[[["tuple","list"]]]')
    assert both()['drivers'][2]['models'] == ['tuple']
    cache.write_bytes(b'{"models":[{"slug":"with-ignored","unused":1,"unused":2,"visibility":"list"}]}')
    assert both()['drivers'][2]['models'] == ['with-ignored']

    for data in (b'not json', b'{"models":[]}', b'{"models":null}', b'{}',
                 b'{"models":[{"slug":"hidden","visibility":"hide"}]}',
                 b'{"models":[{"slug":"valid","visibility":"list"},{"visibility":"list"}]}',
                 b'{"models":[{"slug":"bad","visibility":1}]}',
                 b'{"models":[{"slug":"bad","slug":"again","visibility":"list"}]}',
                 b'{"models":[{"slug":"\xff","visibility":"list"}]}',
                 valid.ljust(cache_limit + 1)):
        cache.write_bytes(data)
        assert both() == fallback
    cache.unlink()
    cache.symlink_to(default_cache)
    assert both() == fallback
    cache.unlink()
    os.mkfifo(cache, 0o600)
    assert both() == fallback
    cache.unlink()

    for fields in (dict(input={'driver': 'claude'}), dict(input=None), dict(input=[]),
                   dict(identity='Ada'), dict(originator='anonymous'), dict(extra=True)):
        assert both(1, **fields)['error']['code'] == 'API_INPUT_INVALID'
    print(f'{count} paired drivers.models wire cases matched')
