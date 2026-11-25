# Prints the matches zsh offers for a command line, one per line.
#
#   zsh -f zsh_capture.zsh <setup-file> <completion-file> <command line>
#
# A completion function only runs inside the line editor, so this starts an
# interactive zsh on a pty, has it source the setup file (which loads the
# completion file and wraps compadd to print every match), types the command
# line and a tab, and relays what the wrapper printed.
zmodload zsh/zpty || exit 3
export GITGUM_COMPLETION_FILE=$2
zpty z zsh -f -i
zpty -w z "source ${(q)1}"
local line
integer n=0 ready=0
while zpty -r z line; do
  line=${line%$'\r'}
  if (( ! ready )); then
    if [[ $line == *@@READY@@* && $line != *print* ]]; then
      ready=1
      zpty -w -n z "$3"$'\t'
    fi
    continue
  fi
  [[ $line == *@@DONE@@* ]] && break
  [[ $line == *@@HIT@@* ]] && print -r -- "${line##*@@HIT@@}"
  (( ++n > 2000 )) && break
done
zpty -d z 2>/dev/null
