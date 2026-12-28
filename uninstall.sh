#!/bin/sh
# Run on the station. Keep the invocation last so a truncated download is inert.
uninstall_alice2ma() (
    set -eu
    umask 077
    mode=${1:-remove}
    case "$mode" in remove|--dry-run|--no-restart) ;; *) echo 'Используйте --dry-run или --no-restart.' >&2; exit 1;; esac
    fail() { echo "Alice2MA: $*" >&2; exit 1; }
    yam=/data/yam/bin/yam-run
    plugins=/data/yam/share/luna/plugins
    init=/etc/init.d
    q=/system/vendor/quasar
    cfg=$q/quasar.cfg
    api=http://127.0.0.1:8099/api/plugins
    post() { curl -fsS --noproxy '*' --max-time 25 -X POST "$api/$1" >/dev/null; }
    [ "$(id -u)" = 0 ] || fail 'Запустите на Станции от root.'
    [ -x "$yam" ] || fail 'YAM не найден.'
    [ -f "$cfg" ] || fail 'Не найден quasar.cfg.'
    mkdir /tmp/alice2ma-setup.lock || fail 'Уже идёт установка или удаление.'
    writable=0
    close_root() {
        if [ "$writable" = 1 ]; then
            mount -o remount,ro / || return 1
            writable=0
        fi
    }
    cleanup() {
        result=$?
        trap - EXIT INT TERM HUP
        close_root || { echo 'Не удалось вернуть режим чтения /.' >&2; result=1; }
        rmdir /tmp/alice2ma-setup.lock
        exit "$result"
    }
    trap cleanup EXIT
    trap 'exit 1' INT TERM HUP
    list=$("$yam" list)
    ids=
    dirs=
    hooks=
    for manifest in "$plugins"/*/plugin.toml; do
        [ -f "$manifest" ] || continue
        grep -q '^name = "Alice2MA"$' "$manifest" || continue
        folder=${manifest%/*}
        id=${folder##*/}
        echo "$id" | grep -Eq '^[a-z0-9]+\.[a-z0-9]+$' || fail 'Неизвестный идентификатор плагина.'
        grep -Fxq "id = \"$id\"" "$manifest" || fail 'Идентификаторы плагина не совпадают.'
        package=$(echo "$id" | tr . /)
        echo "$list" | awk -v p="$package" '$1==p{found=1} END{exit !found}' || fail "Пакет $package отсутствует в YAM."
        if [ "$id" = alice2ma.bridge ]; then
            dir=alice2ma
        else
            grep -Eq '^version = "0\.[23]\.[0-9]+"$' "$manifest" || fail 'Неизвестная версия старого сервиса.'
            dir=$(echo "$id" | tr . -)
        fi
        [ ! -L "/data/$dir" ] || fail "Неожиданная ссылка /data/$dir."
        ids="$ids $id"
        dirs="$dirs $dir"
        for hook in "$init/S96$dir" "$init/.$dir.disabled"; do
            [ -e "$hook" ] || continue
            [ -f "$hook" ] && [ ! -L "$hook" ] && grep -Fq "/plugins/$id/bin/bridge" "$hook" &&
                grep -Fq "/data/$dir" "$hook" || fail "Неизвестный загрузочный скрипт $hook."
            hooks="$hooks $hook"
        done
    done

    # A migration can leave two file mounts stacked on the same target.
    # Check every source before changing anything, then verify the visible
    # inode again before each unmount. Never overwrite the factory file.
    layers=0
    sources=$(awk -v path="$cfg" '$5==path {print $4}' /proc/self/mountinfo)
    for src in $sources; do
        known=0
        for dir in $dirs; do
            if [ "$src" = "/$dir/quiet.cfg" ] && [ -f "/data$src" ]; then known=1; fi
        done
        [ "$known" = 1 ] || fail 'Обнаружено стороннее монтирование quasar.cfg. Удаление отменено.'
        layers=$((layers+1))
    done
    if [ -z "$ids" ]; then
        [ ! -e "$init/S96alice2ma" ] && [ ! -d /data/alice2ma ] || fail 'Найдены остатки неполной установки без манифеста.'
        echo 'Alice2MA уже удалён.'
        exit 0
    fi
    curl -fsS --noproxy '*' --max-time 5 "$api" >/dev/null || fail 'Проверьте доступность Luna.'
    echo "Плагины:$ids. Слоёв заглушения: $layers."
    restart=0
    if [ "$layers" -gt 0 ] && [ "$mode" != --no-restart ]; then
        if [ -x "$q/run.sh" ] && [ -x "$q/quasar_launcher2" ] && [ -f "$q/launch.json" ]; then
            for pid in $(pidof quasar_launcher2 || true); do
                if [ "/proc/$pid/exe" -ef "$q/quasar_launcher2" ]; then
                    [ "$restart" = 0 ] || fail 'Запущено несколько экземпляров Quasar.'
                    restart=$pid
                fi
            done
        fi
        if [ "$restart" = 0 ]; then echo 'Для возврата звука потребуется перезагрузка.'; fi
    fi
    if [ "$mode" = --dry-run ]; then
        echo 'Проверка завершена. Ничего не изменено.'
        exit 0
    fi

    # An empty snapshot after Stop gives the plugin time to restore both
    # logical and hardware voice levels before Luna terminates the process.
    idle() {
        [ ! -s /tmp/directiveSequencerState.proto ] || fail 'Скажите «Алиса, стоп», дождитесь остановки музыки и повторите команду.'
    }
    idle
    sleep 4
    idle
    rootmode=$(awk '$2=="/"{print $4;exit}' /proc/mounts)
    backup=$(mktemp -d /data/alice2ma-backup.XXXXXX)
    echo "Резервная копия: $backup"
    for id in $ids; do post "$id/service/disable"; done
    if [ -n "$hooks" ]; then
        case "$rootmode" in
            ro,*) mount -o remount,rw /; writable=1;;
            rw,*) ;;
            *) fail 'Не удалось определить режим корневого раздела.';;
        esac
        for hook in $hooks; do
            cp "$hook" "$backup/"
            unlink "$hook"
        done
        close_root
    fi
    remaining=$layers
    while [ "$remaining" -gt 0 ]; do
        known=0
        for dir in $dirs; do
            if [ "$cfg" -ef "/data/$dir/quiet.cfg" ]; then known=1; fi
        done
        [ "$known" = 1 ] || fail 'Файл Quasar изменился. Проверьте монтирования.'
        umount "$cfg"
        remaining=$((remaining-1))
    done
    [ -s "$cfg" ] && ! grep -Fq '_silence mute=true' "$cfg" || fail 'Проверьте штатную конфигурацию Quasar.'
    if [ "$restart" != 0 ]; then
        # run.sh launches Quasar without repeating the full boot/OTA scripts.
        [ "/proc/$restart/exe" -ef "$q/quasar_launcher2" ] || fail 'Quasar изменился. Перезагрузите Станцию.'
        kill -TERM "$restart"
        tries=0
        while kill -0 "$restart" 2>/dev/null; do
            tries=$((tries+1))
            [ "$tries" -le 20 ] || fail 'Quasar ещё работает. Перезагрузите Станцию и повторите удаление.'
            sleep 1
        done
        (
            cd "$q"
            export GST_PLUGIN_PATH="$q/libs" PATH="$PATH:$q"
            "$q/run.sh" </dev/null >/dev/null 2>&1
        ) || fail 'Перезагрузите Станцию для запуска Quasar и повторите удаление.'
        sleep 3
        pidof quasar_launcher2 >/dev/null || fail 'Перезагрузите Станцию для запуска Quasar и повторите удаление.'
    elif [ "$layers" -gt 0 ]; then
        echo 'Перезагрузите Станцию, чтобы Quasar применил штатную конфигурацию.'
    fi
    for id in $ids; do
        package=$(echo "$id" | tr . /)
        "$yam" remove "$package"
        if [ "$id" = alice2ma.bridge ]; then dir=alice2ma; else dir=$(echo "$id" | tr . -); fi
        if [ -d "/data/$dir" ]; then mv "/data/$dir" "$backup/"; fi
    done
    post rescan
    echo 'Alice2MA удалён. YAM и Luna оставлены на Станции.'
)
uninstall_alice2ma "$@"
