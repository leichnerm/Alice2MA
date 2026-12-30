#!/bin/sh
# Run on a prepared station. Keep the final invocation last for curl | sh.
install_alice2ma() (
    set -eu
    umask 077
    fail() { echo "Alice2MA: $*" >&2; exit 1; }
    mode=default
    requested=
    while [ "$#" -gt 0 ]; do
        case "$1" in
            --version)
                [ -z "$requested" ] && [ -n "${2:-}" ] || fail 'Укажите одну версию после --version.'
                requested=$2
                shift;;
            --ask|--open|--check)
                [ "$mode" = default ] || fail 'Выберите один режим установки.'
                mode=$1;;
            *) fail 'Используйте --version НОМЕР, --ask, --open или --check.';;
        esac
        shift
    done
    stable=0.5.0
    echo "$stable" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$' || fail 'Некорректная стабильная версия.'
    version=${requested:-$stable}
    release() {
        tag=release/v$1
        case "$1" in
            # release pins
            0.5.1-rc.1) digest=deb1820da29c46a759ef748a6c21ecada7a4ab54f2e5666788ee96e10ac8fa86;;
            0.5.1-rc) digest=61242d9d549047dca42bb5f8fb10296b621efe70463bc671d7eba7c654e4e8f9;;
            0.5.0) digest=a7b415113be29eca991f3a6a99dc2f923c0b795f4334281559f5af6d77139802;;
            0.4.1) digest=f163f68dbcb911ee2fa167357f8517271e3a235531d5a439623a38a3ee8f9935; tag=v0.4.1;;
            *) fail "Нет проверенного пакета $1. Обновление отменено.";;
        esac
        base=https://github.com/leichnerm/Alice2MA/releases/download/$tag
    }
    release "$version"
    yam=/data/yam/bin/yam-run
    plugins=/data/yam/share/luna/plugins
    name=alice2ma.bridge
    plugin=$plugins/$name
    bridge=$plugin/bin/bridge
    data=/data/alice2ma
    init=/etc/init.d
    hook=$init/S96alice2ma
    cfg=/system/vendor/quasar/quasar.cfg
    api=http://127.0.0.1:8099/api/plugins
    post() { curl -fsS --noproxy '*' --max-time 15 -X POST "$api/$1" >/dev/null; }
    fetch() { curl -fLsS --proto '=https' --proto-redir '=https' --retry 2 --connect-timeout 12 --max-time 150 "$base/$1" -o "$tmp/$1"; }
    [ "$(id -u)" = 0 ] || fail 'Запустите на Станции от root.'
    [ -x "$yam" ] && [ -x /data/yam/bin/luna ] || fail 'Сначала установите YAM и Luna с поддержкой бинарных плагинов.'
    [ -f "$cfg" ] && [ -x "$init/rcS" ] || fail 'Неизвестный загрузчик или путь Quasar.'
    [ -x "$init/S97quasar" ] || [ -x "$init/S98quasar" ] || [ -x "$init/S99quasar" ] || fail 'Не подтверждён порядок запуска Quasar.'
    curl -fsS --noproxy '*' --max-time 5 "$api" >/dev/null || fail 'Локальный API Luna недоступен.'
    list=$("$yam" list)
    platform=$(echo "$list" | awk '$1=="yam/luna"{print $3}')
    case "$platform" in ''|*[!a-zA-Z0-9_-]*) fail 'Не определён профиль Luna.';; esac
    current=$(echo "$list" | awk '$1=="alice2ma/bridge"{print $2}')
    # An explicit RC opt-in never authorizes an implicit downgrade.
    if [ -z "$requested" ] && [ -n "$current" ] && awk -v a="${current%%-*}" -v b="$stable" 'BEGIN {
        split(a,x,"[.]"); split(b,y,"[.]")
        for (i=1;i<=3;i++) if (x[i]+0!=y[i]+0) exit (x[i]+0>y[i]+0 ? 0 : 1)
        exit 1
    }'; then
        echo "Установлено: $current. Стабильная версия: $stable. Для возврата укажите --version $stable."
        exit 0
    fi
    if [ "$mode" = --check ]; then
        echo "Установлено: ${current:-нет}. Версия установщика: $version ($platform)."
        if [ "$current" = "$version" ]; then echo 'Обновление не требуется.'
        elif [ -n "$current" ]; then release "$current"; echo "Доступно обновление до $version."
        else echo 'Доступна установка.'; fi
        exit 0
    fi
    if [ "$current" = "$version" ] && [ -x "$hook" ] && [ -x "$bridge" ]; then
        "$bridge" setup-check "$data" alice2ma after
        echo "Alice2MA $version уже работает."
        exit 0
    fi
    old=
    if [ -n "$current" ]; then
        [ "$current" != "$version" ] || fail 'Текущая установка неполна.'
        [ "$mode" = default ] || fail 'Для обновления запустите без аргументов. Доступ меняется в панели.'
        release "$current"
        [ -d "$data" ] && [ ! -L "$data" ] && [ -x "$bridge" ] && [ -x "$hook" ] &&
            cmp "$hook" "$plugin/S96alice2ma" && grep -Fxq "version = \"$current\"" "$plugin/plugin.toml" ||
            fail 'Проверьте целостность существующей установки.'
        payload=/data/yam/pkgs/alice2ma/bridge/$current/share/luna/plugins/$name/bin/bridge
        cmp "$bridge" "$payload" || fail 'Найдена локально изменённая копия bridge.'
        "$bridge" setup-check "$data" alice2ma after
    else
        [ ! -e "$hook.new" ] && [ ! -e "$hook" ] && [ ! -e "$data" ] || fail 'Найдены данные другой установки. Перезапись отменена.'
        for manifest in "$plugins"/*/plugin.toml; do
            [ -f "$manifest" ] || continue
            grep -q '^name = "Alice2MA"$' "$manifest" || continue
            [ -z "$old" ] || fail 'Найдено несколько установок.'
            grep -Eq '^version = "0\.[23]\.[0-9]+"$' "$manifest" || fail 'Неизвестная версия плагина.'
            folder=${manifest%/*}
            old=${folder##*/}
            case "$old" in ''|*[!a-z0-9.]*|.*|*..*) fail 'Неизвестный идентификатор.';; esac
            legacy=$(echo "$old" | tr . -)
            source=/data/$legacy
            oldhook=$init/S96$legacy
            [ -f "$source/password" ] && [ -f "$source/config.json" ] && [ -f "$oldhook" ] || fail 'Предыдущая установка неполна.'
            [ ! -e "$init/.$legacy.disabled" ] || fail 'Обнаружена старая копия загрузчика.'
        done
    fi
    if [ "$mode" = --ask ]; then
        login=alice2ma
        printf 'Логин панели: ' >/dev/tty
        IFS= read -r login </dev/tty
        trap 'stty echo </dev/tty; exit 1' INT TERM HUP EXIT
        stty -echo </dev/tty
        printf 'Пароль (от 10 символов): ' >/dev/tty
        IFS= read -r secret </dev/tty
        printf '\nПовторите пароль: ' >/dev/tty
        IFS= read -r again </dev/tty
        stty echo </dev/tty
        trap - INT TERM HUP EXIT
        printf '\n'
        [ "$secret" = "$again" ] || fail 'Пароли не совпадают.'
        unset again
    fi
    mkdir /tmp/alice2ma-setup.lock || fail 'Установка уже запущена.'
    tmp=$(mktemp -d /tmp/alice2ma.XXXXXX) || { rmdir /tmp/alice2ma-setup.lock; exit 1; }
    installed=0 stopped=0 created=0 mounted=0 bound=0 writable=0 replaced=0 started=0 committed=0
    rootmode=$(awk '$2=="/"{print $4;exit}' /proc/mounts)
    write_root() {
        case "$rootmode" in
            ro,*) mount -o remount,rw / || return 1; writable=1;;
            rw,*) ;;
            *) return 1;;
        esac
    }
    close_root() {
        if [ "$writable" = 1 ]; then mount -o remount,ro / || return 1; writable=0; fi
    }
    idle() {
        [ ! -s /tmp/directiveSequencerState.proto ] || fail 'Скажите «Алиса, стоп» перед обновлением.'
    }
    start_panel() {
        post rescan
        started=1
        post "$name/service/enable"
        tries=0
        until "$bridge" setup-check "$data" alice2ma "$phase" 2>"$tmp/check.log"; do
            tries=$((tries+1))
            if [ "$tries" -ge 12 ]; then cat "$tmp/check.log" >&2; fail 'Ошибка запуска панели.'; fi
            sleep 1
        done
    }
    rollback() {
        if [ "$started" = 1 ]; then post "$name/service/disable" || return 1; fi
        packages=$("$yam" list) || return 1
        active=$(echo "$packages" | awk '$1=="alice2ma/bridge"{print $2}')
        if [ "$active" != "$current" ]; then
            "$yam" install -y "$backup/previous.yampkg" || return 1
        fi
        # Restore the actual binary, including local builds of the same version.
        if ! cmp -s "$backup/bridge" "$payload"; then
            cp "$backup/bridge" "$payload.restore" && chmod 755 "$payload.restore" &&
                mv "$payload.restore" "$payload" || return 1
        fi
        if [ ! -e "$bridge" ]; then ln -s "$payload" "$bridge" || return 1; fi
        for f in config.json access.json password; do
            if [ -f "$backup/$f" ]; then cp -p "$backup/$f" "$data/$f" || return 1; fi
        done
        post rescan && post "$name/service/enable" || return 1
        tries=0
        until "$bridge" setup-check "$data" alice2ma "$phase"; do
            tries=$((tries+1))
            [ "$tries" -lt 12 ] || return 1
            sleep 1
        done
        echo "Восстановлена версия $current."
    }
    cleanup() {
        code=$?
        trap - EXIT INT TERM HUP
        set +e
        if [ "$committed" = 0 ] && [ -n "$current" ]; then
            if [ "$stopped" = 1 ]; then
                rollback || echo "Автоматический откат не завершён. Резервная копия: $backup" >&2
            fi
        elif [ "$committed" = 0 ]; then
            echo 'Установка не завершена. Отменяю изменения.' >&2
            if [ "$started" = 1 ]; then post "$name/service/disable"; fi
            if [ "$bound" = 1 ]; then umount "$cfg" || echo 'Проверьте монтирование Quasar.' >&2; fi
            if [ "$replaced" = 1 ] && write_root; then
                rm -f "$hook" "$hook.new"
                if [ -n "$old" ] && [ -f "$init/.$legacy.disabled" ]; then mv "$init/.$legacy.disabled" "$oldhook"; fi
            fi
            if [ "$installed" = 1 ]; then "$yam" remove alice2ma/bridge; post rescan; fi
            if [ "$created" = 1 ]; then mv "$data" "$data.failed.$$"; fi
            if [ "$stopped" = 1 ]; then post "$old/service/enable" || echo 'Проверьте прежний сервис в Luna.' >&2; fi
        fi
        close_root || echo 'Проверьте режим монтирования /.' >&2
        if [ "$mounted" = 1 ]; then umount "$tmp/stock"; fi
        # Never recursively remove a directory containing a bind mount.
        rmdir "$tmp/stock" 2>/dev/null
        rm -f "$tmp"/*.yampkg "$tmp/SHA256SUMS" "$tmp/quiet.cfg" "$tmp/live" "$tmp/check.log" "$tmp/status"
        rmdir "$tmp" /tmp/alice2ma-setup.lock
        exit "$code"
    }
    trap cleanup EXIT
    trap 'exit 1' INT TERM HUP
    file=Alice2MA-$platform.yampkg
    echo "Alice2MA $version · $platform"
    download() {
        release "$1"
        fetch SHA256SUMS
        manifest_hash=$(sha256sum "$tmp/SHA256SUMS")
        [ "${manifest_hash%% *}" = "$digest" ] || fail 'Не совпала контрольная сумма списка пакетов.'
        expected=$(awk -v file="$file" '$2==file{print $1}' "$tmp/SHA256SUMS")
        [ "${#expected}" = 64 ] || fail 'Нет пакета для этого профиля.'
        fetch "$file"
        actual=$(sha256sum "$tmp/$file")
        [ "${actual%% *}" = "$expected" ] || fail 'Контрольная сумма пакета не совпала.'
    }
    if [ -n "$current" ]; then
        idle
        download "$current"
        mv "$tmp/$file" "$tmp/previous.yampkg"
    fi
    download "$version"
    if [ -n "$current" ]; then
        idle
        sleep 4
        idle
        backup=$(mktemp -d /data/alice2ma-backup.XXXXXX)
        echo "Резервная копия: $backup"
        mv "$tmp/previous.yampkg" "$backup/previous.yampkg"
        cp "$bridge" "$backup/bridge"
        cp "$hook" "$backup/S96alice2ma"
        for f in config.json access.json password quiet.cfg; do
            if [ -f "$data/$f" ]; then cp -p "$data/$f" "$backup/$f"; fi
        done
        phase=after
        if [ "$cfg" -ef "$data/quiet.cfg" ]; then phase=live; fi
        idle
        stopped=1
        post "$name/service/disable"
        "$yam" install -y "$tmp/$file"
        cmp "$hook" "$plugin/S96alice2ma" || fail 'Изменился загрузчик. Нужна отдельная миграция.'
        grep -Fxq "version = \"$version\"" "$plugin/plugin.toml" || fail 'Версия пакета не совпала.'
        start_panel
        committed=1
        echo "Alice2MA обновлён с $current до $version. Настройки и доступ сохранены."
        exit 0
    fi
    mkdir "$tmp/stock"
    mount -o bind /system/vendor/quasar "$tmp/stock"
    mounted=1
    if [ -n "$old" ]; then
        # A running binary plugin holds a shared YAM lock. Authenticate
        # before stopping it, without exposing credentials in argv.
        auth=$(printf '%s:%s' "${old%%.*}" "$(cat "$source/password")" | base64 | tr -d '\r\n')
        printf 'header = "Authorization: Basic %s"\n' "$auth" |
            curl -fsS --noproxy '*' --max-time 5 -K - http://127.0.0.1:8077/status -o "$tmp/status"
        unset auth
        grep -Eq '"Mode":"(idle|paused)"' "$tmp/status" && ! grep -q '"Separate":true' "$tmp/status" ||
            fail 'Остановите музыку перед установкой.'
        echo 'Переношу настройки и пароль. Исходные данные сохраняются.'
        stopped=1
        post "$old/service/disable"
    fi
    "$yam" install -y "$tmp/$file"
    installed=1
    "$bridge" setup-stage "$tmp" "$old"
    umount "$tmp/stock"
    mounted=0
    if [ -z "$old" ] && [ -f "$tmp/live" ]; then
        fail 'Найдена активная подмена Quasar без прежнего сервиса.'
    fi
    mkdir "$data"
    created=1
    if [ -n "$old" ]; then
        cp "$source/config.json" "$source/password" "$data/"
        chmod 600 "$data/config.json" "$data/password"
        cmp "$source/config.json" "$data/config.json"
        cmp "$source/password" "$data/password"
    fi
    case "$mode" in
        --ask) printf '%s\n%s\n' "$login" "$secret" | "$bridge" setup-access custom; unset secret;;
        --open) "$bridge" setup-access open;;
    esac
    cp "$tmp/quiet.cfg" "$data/quiet.cfg"
    write_root
    replaced=1
    cp "$plugin/S96alice2ma" "$hook.new"
    chmod 755 "$hook.new"
    if [ -n "$old" ]; then mv "$oldhook" "$init/.$legacy.disabled"; fi
    mv "$hook.new" "$hook"
    close_root
    phase=after
    if [ -f "$tmp/live" ]; then
        mount -o bind "$data/quiet.cfg" "$cfg"
        bound=1
        phase=live
    fi
    start_panel
    committed=1
    echo "Alice2MA $version · http://<адрес-станции>:8077"
    case "$mode" in
        --ask) echo "Логин: $login";;
        --open) echo 'Доступ без пароля. Используйте только в доверенной сети.';;
        *) echo 'Логин: alice2ma'
           if [ -z "$old" ]; then echo "Пароль доступен локально: cat $data/password"; else echo 'Пароль сохранён.'; fi;;
    esac
    if [ "$bound" = 0 ]; then echo 'Завершите настройку в панели, включите передачу и перезагрузите Станцию.'; fi
)
install_alice2ma "$@"
