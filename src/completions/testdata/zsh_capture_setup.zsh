# Sourced by the interactive zsh that zsh_capture.zsh starts. Loads the
# completion system and the script under test, then makes every match visible
# on stdout: compadd is wrapped to print what it would have added.
PROMPT=
unsetopt zle_bracketed_paste 2>/dev/null
autoload -U compinit
compinit -u -D
source "$GITGUM_COMPLETION_FILE"
bindkey '^I' complete-word
zstyle ':completion:*' insert-tab false
compadd() {
    if [[ ${@[1,(i)(-|--)]} == *-(O|A|D)\ * ]]; then
        builtin compadd "$@"
        return
    fi
    local -a __hits
    builtin compadd -A __hits "$@"
    local __h
    for __h in $__hits; do
        print -r -- "@@HIT@@$__h"
    done
}
__capture_done() { print -r -- "@@DONE@@"; exit }
comppostfuncs=(__capture_done)
print -r -- "@@READY@@"
