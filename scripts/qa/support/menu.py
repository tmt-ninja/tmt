"""Stands in for an agent that shows a question in its terminal. Usage: menu.py FOLDER

It draws a menu as Claude Code does and writes each answer as a line of FOLDER/answers. The case plays
the agent and the person at the terminal: the file FOLDER/ask holds the name of the menu that opens, and
FOLDER/close closes it unanswered. The menu always opens with its first option selected."""
import os, select, sys, termios, tty

RULE = '─' * 40 + '\n'
MENUS = {
    'permission': (RULE + ' Bash command\n\n   terraform apply -target=module.cdn\n   Apply the CDN change\n\n Do you want to proceed?\n',
                   ['Yes', "Yes, and don't ask again for terraform apply commands in /work", 'No'], '\n Esc to cancel · Tab to amend\n'),
    'claude-command': (RULE + ' Bash command\n\n   npm run test:contract -- --update-snapshots && rm -rf build\n   Run the contract tests\n\n Do you want to proceed?\n',
                       ['Yes', "Yes, and don't ask again for npm run commands in /work", 'No'], '\n Esc to cancel · Tab to amend\n'),
    'codex-command': ('• Ran git status\n\n  Would you like to run the following command?\n\n  Reason: the contract test needs the network\n\n'
                      '  $ npm run test:contract -- --update-snapshots && rm -rf build\n\n    printf done\n\n',
                      ['Yes, proceed (y)', "Yes, and don't ask again for this command (p)", 'No, and tell Codex what to do differently (esc)'],
                      '\n  Press enter to confirm or esc to cancel\n'),
    # Longer than what TMT reads above the options.
    'long-command': (RULE + ' Bash command\n\n   rm -rf build\n' + ''.join(f'   echo step {n}\n' for n in range(26)) + '\n Do you want to proceed?\n',
                     ['Yes', 'No'], '\n Esc to cancel · Tab to amend\n'),
    'question': (' ☐ Database\n\nWhich database should the new order history use?\n\n',
                 ['Keep PostgreSQL', 'Move to ClickHouse', 'Type something.'], '\nEnter to select · ↑/↓ to navigate · Esc to cancel\n'),
}


def put(text):
    os.write(1, ('\x1b[2J\x1b[H' + text).replace('\n', '\r\n').encode())


def take(path):
    """Reads and removes an order of the case."""
    try:
        with open(path) as file:
            text = file.read().strip()
        os.unlink(path)
        return text
    except FileNotFoundError:
        return None


def main(folder):
    before = termios.tcgetattr(0)
    tty.setraw(0)
    shown, at, typed = None, 0, ''

    def draw():
        head, options, foot = MENUS[shown]
        rows = [(typed if typed and i == len(options) - 1 else option) for i, option in enumerate(options)]
        put(head + ''.join(f'{" ❯" if i == at else "  "} {i + 1}. {row}\n' for i, row in enumerate(rows)) + foot)

    def close(result):
        with open(folder + '/answers', 'a') as file:
            file.write(result + '\n')
        put('⏺ Done\n\n' + '─' * 40 + '\n❯ \n' + '─' * 40 + '\n')

    put('MENU-READY\n')
    try:
        while True:
            asked = take(folder + '/ask')
            if asked:
                shown, at, typed = asked, 0, ''
                draw()
            if take(folder + '/close') is not None and shown:
                shown = close('closed at the terminal')
            if not select.select([0], [], [], .05)[0]:
                continue
            key = os.read(0, 4096)
            if key == b'\x03':
                return
            if not shown:
                continue
            count = len(MENUS[shown][1])
            if key in (b'\x1b[A', b'\x1bOA'):
                at = (at - 1) % count
            elif key in (b'\x1b[B', b'\x1bOB'):
                at = (at + 1) % count
            elif key == b'\x1b':
                shown = close('cancelled')
                continue
            elif key == b'\r':
                shown = close(typed or str(at + 1))
                continue
            elif MENUS[shown][1][at].startswith('Type'):
                typed += key.decode('utf-8', 'replace').replace('\x1b[200~', '').replace('\x1b[201~', '')
            draw()
    finally:
        termios.tcsetattr(0, termios.TCSANOW, before)


if __name__ == '__main__':
    main(sys.argv[1])
