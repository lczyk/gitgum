_gitgum_completion() {
    local i cur prev opts cmd
    COMPREPLY=()
    if [[ "${BASH_VERSINFO[0]}" -ge 4 ]]; then
        cur="$2"
    else
        cur="${COMP_WORDS[COMP_CWORD]}"
    fi
    prev="$3"
    cmd=""

    for i in "${COMP_WORDS[@]:0:COMP_CWORD}"; do
        case "${cmd},${i}" in
            ",$1")
                cmd="gitgum"
                ;;
            gitgum,clone)
                cmd="gitgum_clone"
                ;;
            gitgum,switch)
                cmd="gitgum_switch"
                ;;
            gitgum,branch|gitgum,b)
                cmd="gitgum_branch"
                ;;
            gitgum,checkout-pr)
                cmd="gitgum_checkout_pr"
                ;;
            gitgum,add-remote)
                cmd="gitgum_add_remote"
                ;;
            gitgum,completion)
                cmd="gitgum_completion"
                ;;
            gitgum,status|gitgum,s)
                cmd="gitgum_status"
                ;;
            gitgum,push|gitgum,p)
                cmd="gitgum_push"
                ;;
            gitgum,pull)
                cmd="gitgum_pull"
                ;;
            gitgum,tree|gitgum,t)
                cmd="gitgum_tree"
                ;;
            gitgum,diff)
                cmd="gitgum_diff"
                ;;
            gitgum,doctor)
                cmd="gitgum_doctor"
                ;;
            gitgum,clean)
                cmd="gitgum_clean"
                ;;
            gitgum,delete)
                cmd="gitgum_delete"
                ;;
            gitgum,replay-list)
                cmd="gitgum_replay_list"
                ;;
            gitgum,empty)
                cmd="gitgum_empty"
                ;;
            gitgum,release)
                cmd="gitgum_release"
                ;;
            gitgum,worktree-switch|gitgum,w|gitgum,worktree-switch+|gitgum,w+)
                cmd="gitgum_worktree_switch"
                ;;
            gitgum,worktree-switch-|gitgum,w-)
                cmd="gitgum_worktree_switch_back"
                ;;
        esac
    done

    case "${cmd}" in
        gitgum)
            opts="-h --help -v --version clone switch branch checkout-pr add-remote completion status push pull tree diff doctor clean delete replay-list empty release worktree-switch"
            COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
            return 0
            ;;
        gitgum_switch|gitgum_branch|gitgum_checkout_pr|gitgum_add_remote|gitgum_push|gitgum_pull|gitgum_doctor|gitgum_delete|gitgum_empty|gitgum_worktree_switch_back)
            opts="-h --help"
            COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
            return 0
            ;;
        gitgum_tree)
            opts="--max-count -n --reverse -r --no-head-float --watch -w -h --help"
            COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
            return 0
            ;;
        gitgum_diff)
            opts="--mode -m --watch -w -h --help"
            COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
            return 0
            ;;
        gitgum_status)
            opts="all branch remote worktree changes head -a --all --flat -w --watch -h --help"
            COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
            return 0
            ;;
        gitgum_completion)
            opts="bash fish zsh nu --cd -h --help"
            COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
            return 0
            ;;
        gitgum_clone)
            opts="--depth -h --help"
            COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
            return 0
            ;;
        gitgum_clean)
            opts="--changes --untracked --ignored --all -y --yes -h --help"
            COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
            return 0
            ;;
        gitgum_replay_list)
            local branches
            branches="$(git for-each-ref --format='%(refname:short)' refs/heads refs/remotes 2>/dev/null)"
            COMPREPLY=( $(compgen -W "${branches}" -- "${cur}") )
            return 0
            ;;
        gitgum_release)
            opts="patch minor major -f --force -h --help"
            COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
            return 0
            ;;
        gitgum_worktree_switch)
            local numbers
            numbers="$(git worktree list --porcelain 2>/dev/null | awk '/^worktree /{p=substr($0,10); n=split(p,a,"/"); b=a[n]; if(m==""){m=b; print 1; next} if(index(b,m"-")==1){s=substr(b,length(m)+2); if(s ~ /^[0-9]+$/) print s+0}}') -h --help"
            COMPREPLY=( $(compgen -W "${numbers}" -- "${cur}") )
            return 0
            ;;
    esac
}

if [[ "${BASH_VERSINFO[0]}" -eq 4 && "${BASH_VERSINFO[1]}" -ge 4 || "${BASH_VERSINFO[0]}" -gt 4 ]]; then
    complete -F _gitgum_completion -o nosort -o bashdefault -o default __GITGUM_CMD__
else
    complete -F _gitgum_completion -o bashdefault -o default __GITGUM_CMD__
fi
