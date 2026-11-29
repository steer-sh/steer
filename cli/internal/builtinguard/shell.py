# Shell-word helpers every guard Steer ships shares; builtinguard.WithShellHelpers
# places them at the guard's marker line.
import os
import re
import shlex


def command_words(command_text):
    """Split a command into words; each run of unquoted shell punctuation is its own word."""
    lexer = shlex.shlex(command_text, posix=True, punctuation_chars=True)
    lexer.whitespace_split = True
    lexer.commenters = ""
    try:
        return list(lexer)
    except ValueError:
        return re.findall(r"[;&|()<>]+|[^\s;&|()<>]+", command_text)


def is_shell_punctuation(word):
    return bool(word) and set(word) <= set(";&|()<>")


def is_redirection(word):
    return is_shell_punctuation(word) and ("<" in word or ">" in word)


def skip_redirections(words, idx):
    while idx < len(words):
        if is_redirection(words[idx]):
            idx += 2
        elif words[idx].isdigit() and idx + 1 < len(words) and is_redirection(words[idx + 1]):
            idx += 3
        else:
            break
    return idx


# Words that run the command after them.
COMMAND_PREFIXES = {"sudo", "command", "env", "nohup", "time", "exec", "builtin"}


def scan_words(command_text):
    """Split a command into words that keep their quotes, so a quoted ">" or ";"
    stays an argument; each run of unquoted shell punctuation is its own word."""
    lexer = shlex.shlex(command_text, posix=False, punctuation_chars=True)
    lexer.whitespace_split = True
    lexer.commenters = ""
    try:
        return list(lexer)
    except ValueError:
        return re.findall(r"[;&|()<>]+|[^\s;&|()<>]+", command_text)


def unquote(word):
    if len(word) >= 2 and word[0] == word[-1] and word[0] in "'\"":
        return word[1:-1]
    return word


def command_segments(words):
    """Split words into simple commands at each unquoted separator."""
    segment = []
    for word in words:
        if is_shell_punctuation(word) and not is_redirection(word):
            if segment:
                yield segment
            segment = []
        else:
            segment.append(word)
    if segment:
        yield segment


def strip_command_prefix(operands):
    """The operands from the command a simple command runs: past its leading
    variable assignments and each prefix word, such as sudo or env, with its flags
    and assignments."""
    while operands and ("=" in operands[0] and not operands[0].startswith("-")):
        operands = operands[1:]
    while operands and os.path.basename(operands[0]) in COMMAND_PREFIXES:
        operands = operands[1:]
        while operands and (operands[0].startswith("-") or "=" in operands[0]):
            operands = operands[1:]
    return operands
