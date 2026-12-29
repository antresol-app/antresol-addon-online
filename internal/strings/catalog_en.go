package strings

import . "github.com/antresol-app/antresol-addon-online/internal/corecopy/i18n"

// Watch Online (internal/online): its refusals, statuses and errors. It
// left the core's catalogs with the code.
func init() {
	Register(EN, map[string]string{
		// online: Watch Online
		// the gate and TMDB (the core's catalogs have the same keys; the
		// addon registers its own)
		"Недоступно для этого профиля":                               "Not available for this profile",
		"Неизвестный фильм или сериал":                               "Unknown movie or show",
		"TMDB сейчас недоступен. Попробуйте позже":                   "TMDB is unavailable right now. Try again later",
		"Профиль не найден":                                          "Profile not found",
		"Недоступно в детском профиле":                               "Not available in a kid profile",
		"Онлайн-источники сейчас недоступны":                         "Online sources are unavailable right now",
		"Источник не ответил":                                        "The source didn’t respond",
		"Lampac не пускает: проверьте аккаунт в настройках «Онлайн»": "Lampac refuses access: check the account in the «Online» settings",
		// «Настройки»: Lampac
		"Укажите адрес Lampac вида http://lampac:9118": "Enter a Lampac address like http://lampac:9118",
		"Неизвестный способ входа в Lampac":            "Unknown Lampac sign-in method",
		"Укажите значение для входа в Lampac":          "Enter the value to sign in to Lampac",
		"Время ожидания: от 5 до 120 секунд":           "Wait time: 5 to 120 seconds",
		"Слишком много источников":                     "Too many sources",
		"Неверный источник":                            "Invalid source",
		// «Настройки»: Lampac's own init.conf (internal/lampacconf)
		"Общей папки с Lampac нет: эти настройки недоступны":              "There is no folder shared with Lampac: these settings are unavailable",
		"Сервер не может записать init.conf: нет прав":                    "The server may not write init.conf: no permission",
		"init.conf не читается: исправьте его в самом файле":              "init.conf doesn’t read: fix it in the file itself",
		"Укажите имя источника так, как оно записано в настройках Lampac": "Enter the source’s name as Lampac’s settings write it",
		"Укажите вход или включите прокси":                                "Enter a sign-in or turn on the proxy",
		"Укажите логин и пароль":                                          "Enter the login and the password",
		"Укажите токен":            "Enter the token",
		"Неизвестный способ входа": "Unknown sign-in method",
		"Укажите адрес прокси вида socks5://192.0.2.10:1080, логин и пароль отдельно": "Enter a proxy address like socks5://192.0.2.10:1080, the login and the password separately",
		"Прокси задан в init.conf списком: меняйте его там":                           "The proxy is a list in init.conf: change it there",
		"Lampac не принял общий пароль":                                               "Lampac didn’t accept the shared password",
		"Ничего не нашлось в этом источнике":                                          "Nothing found in this source",
		"Сейчас смотрят слишком много онлайн-видео. Попробуйте позже.":                "Too many online videos are playing right now. Try again later.",
		"Этот формат не поддерживается, выберите другое качество":                     "This format isn’t supported. Choose another quality",
		"Сеанс не найден":                     "Session not found",
		"Слишком много одновременных потоков": "Too many simultaneous streams",
		"Серия %d": "Episode %d",
		// «Продолжить» (internal/hooks): the core's episode label
		"Сезон %d, серия %d": "Season %d, Episode %d",
		"Спецвыпуск %d":      "Special %d",
		"Неверная ссылка":    "Invalid link",
		// «Продолжить отсюда» and «Продолжить на TV» (family.adopt)
		"Нет места, с которого можно продолжить": "There is nothing to continue from",
		"Это место уже изменилось":               "That place has changed",
		// going back to one's own place (RestoreOwn)
		"Своего места здесь нет": "You have no place of your own here",
		// the routes (internal/api) and the start (main)
		"Расширение запускается":    "The addon is starting",
		"Расширение не готово":      "The addon is not ready",
		"Неверный запрос":           "Bad request",
		"Внутренняя ошибка сервера": "Internal server error",
	})
}
