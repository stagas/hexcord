"""Build the native Discordo transport next to the GTK executable."""
import os
from pathlib import Path
import subprocess
import sys

go, system, cpu, output = sys.argv[1:]
arch = {'x86_64': 'amd64', 'x86': '386', 'aarch64': 'arm64'}.get(cpu, cpu)
env = dict(os.environ, GOOS=system, GOARCH=arch, CGO_ENABLED='0')
flags = ['-ldflags=-H=windowsgui'] if system == 'windows' else []
subprocess.run([go, 'build', '-trimpath', '-mod=readonly', *flags, '-o',
                Path(output).resolve(), '.'], cwd=Path(__file__).parent, env=env, check=True)
