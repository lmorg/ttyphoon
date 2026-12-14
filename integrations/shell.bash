{
    # The following code adds ttyphoon integrations into Bash

    #printf "\033_insert;integration\033\\"

    _ttyphoon_capture_active=0

    _output_block_begin() {
        [ -n "$COMP_LINE" ] && return
        [ "$BASH_COMMAND" = "$PROMPT_COMMAND" ] && return
        [ "$_ttyphoon_capture_active" = 1 ] && return

        _ttyphoon_capture_active=1
        local _ttyphoon_cmdline="$BASH_COMMAND"
        local _ttyphoon_cmdline_b64
        local _ttyphoon_env_b64
        _ttyphoon_cmdline_b64=$(printf '%s' "$_ttyphoon_cmdline" | command base64 | command tr -d '\n')
        _ttyphoon_env_b64=$(command env -0 | command base64 | command tr -d '\n')
        printf '\033_begin;output-block;{"CmdLineBase64":"%s","EnvVarsBase64":"%s"}\033\\' \
            "$_ttyphoon_cmdline_b64" "$_ttyphoon_env_b64"
        _ttyphoon_capture_active=0
    }

    _ttyphoon_report_pwd() {
        local LC_ALL=C _ttyphoon_rest="$PWD" _ttyphoon_char _ttyphoon_byte
        local _ttyphoon_host="${HOSTNAME:-${HOST:-localhost}}"
        case "$_ttyphoon_host" in *[!a-zA-Z0-9._-]*|'') _ttyphoon_host=localhost ;; esac
        printf '\033]7;file://%s' "$_ttyphoon_host"
        while [ -n "$_ttyphoon_rest" ]; do
            _ttyphoon_char=${_ttyphoon_rest%"${_ttyphoon_rest#?}"}
            _ttyphoon_rest=${_ttyphoon_rest#?}
            case "$_ttyphoon_char" in
                [a-zA-Z0-9._~/-]) printf '%s' "$_ttyphoon_char" ;;
                *)
                    # Bash 3 can expose non-ASCII bytes as signed values.
                    printf -v _ttyphoon_byte '%d' "'$_ttyphoon_char"
                    printf '%%%02X' "$((_ttyphoon_byte & 255))"
                    ;;
            esac
        done
        printf '\033\\'
    }

    _output_block_end() {
        local _ttyphoon_status=$?
        _ttyphoon_capture_active=1
        printf '\033_end;output-block;{"ExitNum":%s}\033\\' "$_ttyphoon_status"
        _ttyphoon_report_pwd
        _ttyphoon_capture_active=0
    }

    trap '_output_block_begin' DEBUG
    PROMPT_COMMAND='_output_block_end'
}
