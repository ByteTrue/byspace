package desktop

// Only a locale identifier crosses the bridge. Authorization prompts and their
// action labels come from the host, never from a page or a user-supplied URL.
type promptText struct {
	cancel, open, allow, browser, visit    string
	install, update, file, attach, connect string
	consent, input                         string
}

var english = promptText{"Cancel", "Open", "Allow once", "Workspace browser", "Open your own local test site in this workspace?", "Install", "Install BySpace %s and restart?", "Attach file", "Attach", "Connect", "Allow once only on your own marked test page without sensitive data?", "Test input"}
var translations = map[string]*promptText{
	"zh-CN": {"取消", "打开", "仅允许一次", "工作区浏览器", "在此工作区打开你自己的本机测试网站？", "安装", "安装 BySpace %s 并重启？", "附加文件", "附加", "连接", "仅限你自己已标记且不含敏感数据的测试页，允许此次操作？", "测试输入"},
	"es":    {"Cancelar", "Abrir", "Permitir una vez", "Navegador del espacio de trabajo", "¿Abrir tu sitio local de prueba en este espacio de trabajo?", "Instalar", "¿Instalar BySpace %s y reiniciar?", "Adjuntar archivo", "Adjuntar", "Conectar", "¿Permitir una vez solo en tu página de prueba marcada sin datos sensibles?", "Entrada de prueba"},
	"fr":    {"Annuler", "Ouvrir", "Autoriser une fois", "Navigateur de l’espace de travail", "Ouvrir votre site de test local dans cet espace ?", "Installer", "Installer BySpace %s et redémarrer ?", "Joindre un fichier", "Joindre", "Connexion", "Autoriser une fois uniquement sur votre page de test marquée sans données sensibles ?", "Saisie de test"},
	"ja":    {"キャンセル", "開く", "今回のみ許可", "ワークスペースのブラウザ", "このワークスペースでご自身のローカルテストサイトを開きますか？", "インストール", "BySpace %s をインストールして再起動しますか？", "ファイルを添付", "添付", "接続", "機密データのないご自身の指定済みテストページに限り、今回のみ許可しますか？", "テスト入力"},
	"ko":    {"취소", "열기", "한 번 허용", "작업 공간 브라우저", "이 작업 공간에서 본인의 로컬 테스트 사이트를 여시겠습니까?", "설치", "BySpace %s을 설치하고 다시 시작하시겠습니까?", "파일 첨부", "첨부", "연결", "민감한 데이터가 없는 본인의 표시된 테스트 페이지에서만 한 번 허용하시겠습니까?", "테스트 입력"},
	"pt-BR": {"Cancelar", "Abrir", "Permitir uma vez", "Navegador do espaço de trabalho", "Abrir seu site de teste local neste espaço?", "Instalar", "Instalar o BySpace %s e reiniciar?", "Anexar arquivo", "Anexar", "Conectar", "Permitir uma vez apenas na sua página de teste marcada sem dados sensíveis?", "Entrada de teste"},
	"ru":    {"Отмена", "Открыть", "Разрешить один раз", "Браузер рабочего пространства", "Открыть ваш локальный тестовый сайт в этом рабочем пространстве?", "Установить", "Установить BySpace %s и перезапустить?", "Прикрепить файл", "Прикрепить", "Подключить", "Разрешить один раз только на вашей отмеченной тестовой странице без конфиденциальных данных?", "Тестовый ввод"},
	"ar":    {"إلغاء", "فتح", "السماح مرة واحدة", "متصفح مساحة العمل", "هل تريد فتح موقع الاختبار المحلي الخاص بك في مساحة العمل هذه؟", "تثبيت", "هل تريد تثبيت BySpace %s وإعادة التشغيل؟", "إرفاق ملف", "إرفاق", "اتصال", "السماح مرة واحدة فقط على صفحة الاختبار المعلّمة الخاصة بك والخالية من البيانات الحساسة؟", "إدخال الاختبار"},
}

func (w *Window) setLanguage(lang string) { w.promptLocale.Store(translations[lang]) }
func (w *Window) prompts() *promptText {
	if p := w.promptLocale.Load(); p != nil {
		return p
	}
	return &english
}
