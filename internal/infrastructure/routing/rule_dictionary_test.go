package routing

import (
	"strings"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
)

func TestNewRuleDictionary(t *testing.T) {
	dict := NewRuleDictionary()

	if dict == nil {
		t.Fatal("NewRuleDictionary should not return nil")
	}
}

func TestRuleDictionary_ExplicitPrimarySourceVerification(t *testing.T) {
	dict := NewRuleDictionary()
	for _, tc := range []struct {
		text         string
		wantResearch bool
	}{
		{"『北の海』の第2版の発行年を、出版社のページで確認して", true},
		{"対象の制度の開始日を公的機関の公式サイトで確認してください。根拠を示してください。", true},
		{"発表年を提供元の資料で照合してもらえますか？", true},
		{"映画『青い駅』の公開年をスタジオの公式ページで確認して。出典も教えて。", true},
		{"映画『千と千尋の神隠し』が日本で公開されたのは何年？ 映画.comの作品ページで確認して、出典URLも教えて。", true},
		{"映画『架空映画』の日本公開年を調べて。出典も教えて。", true},
		{"映画『架空映画』の日本公開年を、他社の作品ページで確認して。出典も教えて。", false},
		{"ドラマ『アンナチュラル』の脚本は誰？ 出典も教えて。", true},
		{"映画『落下の解剖学』のラストシーンについて、監督はインタビューでどう説明していますか。発言の出典も示してください。", true},
		{"監督はインタビューでどう説明していますか。発言の出典を示さないでください。", false},
		{"アルバム『深海』を発表したバンドと発売年を調べて。出典も教えて。", true},
		{"漫画『ダンジョン飯』の作者は誰？ 出典も教えて。", true},
		{"ゲーム『大神』が最初に発売された機種を調べて。出典も教えて。", true},
		{"小惑星探査機はやぶさ2が着陸した小惑星を調べて。出典も教えて。", true},
		{"はやぶさ2が試料を持ち帰った小惑星の名前を調べて", true},
		{"手元にある報告書を調べないで", false},
		{"出典も教えて。", false},
		{"先に記事を公開して。出典も教えて。", false},
		{"https://example.org/ を送って。出典も教えて。", false},
		{"「誰？ 出典も教えて。」という文を修正して。", false},
		{"映画.comの作品ページで確認しないで", false},
		{"出版社のページで確認しました", false},
		{"出版社のページで確認しないで", false},
		{"出版社のページで確認してくださいとは言っていない", false},
		{"「出版社のページで確認して。」という一文を説明して", false},
		{"`公式ページで確認して`", false},
		{"> 公式ページで確認して", false},
		{"公式ページとは何ですか？", false},
		{"main.goを修正したあと、公式ページで確認して", false},
	} {
		input := newRoutingTurnInput(t, tc.text, "viewer", "viewer-user")
		route, _, _, verification := dict.MatchWithSourceVerification(input)
		if verification != tc.wantResearch || tc.wantResearch && route != routing.RouteRESEARCH {
			t.Errorf("input=%q route=%s source verification=%t; want verification=%t", tc.text, route, verification, tc.wantResearch)
		}
	}
}

func TestRuleDictionary_Match_AllConfiguredKeywords(t *testing.T) {
	dict := NewRuleDictionary()

	seen := 0
	for _, rule := range dict.rules {
		for _, keyword := range rule.keywords {
			seen++
			t.Run(string(rule.route)+"/"+keyword, func(t *testing.T) {
				testTask := newRoutingTurnInput(t, "前置き "+keyword+" 後置き", "line", "U123")

				route, confidence, matched := dict.Match(testTask)
				if !matched {
					t.Fatalf("keyword %q did not match", keyword)
				}
				if route != rule.route {
					t.Fatalf("keyword %q route = %s, want %s", keyword, route, rule.route)
				}
				if confidence != rule.confidence {
					t.Fatalf("keyword %q confidence = %f, want %f", keyword, confidence, rule.confidence)
				}
			})
		}
	}
	if seen == 0 {
		t.Fatal("no routing keywords were checked")
	}
}

func TestRuleDictionary_Match_NoMatch(t *testing.T) {
	dict := NewRuleDictionary()
	testTask := newRoutingTurnInput(t, "普通の会話メッセージ", "line", "U123")

	route, confidence, matched := dict.Match(testTask)

	if matched {
		t.Error("Should not match for normal conversation")
	}

	if route != "" {
		t.Errorf("Route should be empty when not matched, got '%s'", route)
	}

	if confidence != 0.0 {
		t.Errorf("Confidence should be 0.0 when not matched, got %f", confidence)
	}
}

func TestRuleDictionary_Match_ObviousGreetingAsChat(t *testing.T) {
	dict := NewRuleDictionary()

	route, confidence, matched := dict.Match(newRoutingTurnInput(t, "おはようございます", "viewer", "viewer-user"))
	if !matched || route != routing.RouteCHAT || confidence < 0.9 {
		t.Fatalf("greeting match = (%s, %.2f, %t), want CHAT with high confidence", route, confidence, matched)
	}
}

func TestRuleDictionary_DoesNotHideActionBehindGreeting(t *testing.T) {
	dict := NewRuleDictionary()

	route, _, matched := dict.Match(newRoutingTurnInput(t, "おはよう、COREを再起動して", "viewer", "viewer-user"))
	if !matched || route != routing.RouteOPS {
		t.Fatalf("compound greeting route = %s matched=%t, want OPS", route, matched)
	}
}

func TestRuleDictionary_Match_HighConfidenceConversationAsChat(t *testing.T) {
	dict := NewRuleDictionary()
	tests := []string{
		"ProfileExtractorって重いの？",
		"Rawデータ残ってるよね？",
		"30文字以内で「はい」とだけ答えてください。",
		"今の構成をざっくり説明して",
		"これってどう思う？",
		"まず何をすべき？",
	}

	for _, message := range tests {
		t.Run(message, func(t *testing.T) {
			route, confidence, matched := dict.Match(newRoutingTurnInput(t, message, "viewer", "viewer-user"))
			if !matched || route != routing.RouteCHAT || confidence < 0.9 {
				t.Fatalf("conversation match = (%s, %.2f, %t), want CHAT with high confidence", route, confidence, matched)
			}
		})
	}
}

func TestRuleDictionary_HighConfidenceConversationDoesNotHideAmbiguousWork(t *testing.T) {
	dict := NewRuleDictionary()
	for _, message := range []string{
		"COREは動いてる？",
		"ログ残ってる？",
		"このエラーの原因は？",
		"設定合ってる？",
		"COREの状態を答えて",
	} {
		t.Run(message, func(t *testing.T) {
			if route, _, matched := dict.Match(newRoutingTurnInput(t, message, "viewer", "viewer-user")); matched && route == routing.RouteCHAT {
				t.Fatalf("ambiguous work %q was hidden by CHAT fast path", message)
			}
		})
	}
}

func TestRuleDictionary_Match_CreativeWorkUsesWild(t *testing.T) {
	tests := []struct {
		name    string
		message string
	}{
		{
			name:    "drawing",
			message: "この場面を描画して",
		},
		{
			name:    "folktale generation",
			message: "桃太郎の昔話生成をして",
		},
		{
			name:    "prose writing",
			message: "春をテーマに紹介文章を作成して",
		},
	}

	dict := NewRuleDictionary()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testTask := newRoutingTurnInput(t, tt.message, "line", "U123")

			route, confidence, matched := dict.Match(testTask)
			if !matched {
				t.Fatal("creative work should match")
			}
			if route != routing.RouteWILD {
				t.Fatalf("route = %s, want %s", route, routing.RouteWILD)
			}
			if confidence < 0.85 {
				t.Fatalf("confidence = %f, want >= 0.85", confidence)
			}
		})
	}
}

func TestRuleDictionary_Match_CodeKeywords(t *testing.T) {
	tests := []struct {
		name        string
		message     string
		expectRoute routing.Route
	}{
		{
			name:        "実装してのキーワード",
			message:     "このファイルを実装して",
			expectRoute: routing.RouteCODE2,
		},
		{
			name:        "修正してのキーワード",
			message:     "このバグを修正して",
			expectRoute: routing.RouteCODE2,
		},
		{
			name:        "不具合解消のキーワード",
			message:     "直近のSystemログ確認して、不具合解消してください",
			expectRoute: routing.RouteCODE2,
		},
		{
			name:        "対応してのキーワード",
			message:     "ログの中で可逆圧縮できるものは、積極的に圧縮対応してください",
			expectRoute: routing.RouteCODE2,
		},
		{
			name:        "入れておいてのキーワード",
			message:     "CPU負荷を抑える設定を入れておいて",
			expectRoute: routing.RouteCODE2,
		},
		{
			name:        "リファクタリングのキーワード",
			message:     "このコードをリファクタリングして",
			expectRoute: routing.RouteCODE2,
		},
		{
			name:        "テストを追加",
			message:     "テストを追加してください",
			expectRoute: routing.RouteCODE2,
		},
		{
			name:        "ファイル更新依頼",
			message:     "JSON ファイルの text フィールドを更新してください",
			expectRoute: routing.RouteCODE2,
		},
		{
			name:        "システム構築依頼でもコード扱い",
			message:     "これは、システム構築依頼です。/tmp/data/story ディレクトリにある JSON ファイルの text フィールドを更新してください",
			expectRoute: routing.RouteCODE2,
		},
		{
			name:        "ファイルパスと変更指示でコード扱い",
			message:     "README.md に1行だけ変更を入れて。具体的には末尾に確認用コメントを1行追記してください。",
			expectRoute: routing.RouteCODE2,
		},
		{
			name:        "Goファイル修正依頼",
			message:     "internal/adapter/viewer/viewer.html を修正して",
			expectRoute: routing.RouteCODE2,
		},
	}

	dict := NewRuleDictionary()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testTask := newRoutingTurnInput(t, tt.message, "line", "U123")

			route, confidence, matched := dict.Match(testTask)

			if !matched {
				t.Error("Should match code-related keywords")
			}

			if route != tt.expectRoute {
				t.Errorf("Expected route '%s', got '%s'", tt.expectRoute, route)
			}

			if confidence <= 0.7 {
				t.Errorf("Expected high confidence (>0.7), got %f", confidence)
			}
		})
	}
}

func TestRuleDictionary_ReportiveSyntaxDoesNotBecomeWorkRequest(t *testing.T) {
	dict := NewRuleDictionary()
	reportiveMessages := []string{
		"SystemPrompt修正してみたよ",
		"README.mdを修正してみたよ",
		"設定を実装してみました。",
		"設定は実装してあるよ",
		"設定は実装してあります。",
		"設定を実装しておいた",
		"設定を実装しておきました。",
		"設定を実装してもらったよ",
		"設定を実装していただいた。",
		"デプロイしたよ",
		"デプロイしました。",
		"デプロイ済みです",
		"デプロイ完了です",
		"テストを追加しました",
		"テストを追加してみたよ",
		"計画しました",
		"ログを調査してみたよ",
		"画像生成してみたよ",
	}

	for _, message := range reportiveMessages {
		t.Run(message, func(t *testing.T) {
			route, _, matched := dict.Match(newRoutingTurnInput(t, message, "viewer", "viewer-user"))
			if matched {
				t.Fatalf("reportive message route = %s matched=true, want no rule match", route)
			}
		})
	}
}

func TestRuleDictionary_ReportiveSyntaxPreservesCommands(t *testing.T) {
	dict := NewRuleDictionary()
	tests := []struct {
		message string
		route   routing.Route
	}{
		{message: "SystemPromptを修正して", route: routing.RouteCODE2},
		{message: "修正してみたけど、おかしいから直して", route: routing.RouteCODE2},
		{message: "修正してみて", route: routing.RouteCODE2},
		{message: "修正してください", route: routing.RouteCODE2},
		{message: "修正してほしい", route: routing.RouteCODE2},
		{message: "修正しておいて", route: routing.RouteCODE2},
		{message: "デプロイして", route: routing.RouteOPS},
		{message: "テストを追加してください", route: routing.RouteCODE2},
		{message: "計画して", route: routing.RoutePLAN},
		{message: "ログを調査して", route: routing.RouteANALYZE},
		{message: "画像生成して", route: routing.RouteWILD},
	}

	for _, tt := range tests {
		t.Run(tt.message, func(t *testing.T) {
			route, _, matched := dict.Match(newRoutingTurnInput(t, tt.message, "viewer", "viewer-user"))
			if !matched || route != tt.route {
				t.Fatalf("command route = %s matched=%t, want %s", route, matched, tt.route)
			}
		})
	}
}

func TestIsCodeEditRequest(t *testing.T) {
	tests := []struct {
		name    string
		message string
		want    bool
	}{
		{
			name:    "markdown file with edit verb",
			message: "README.md に変更を入れて",
			want:    true,
		},
		{
			name:    "json file with update verb",
			message: "/tmp/test.json を更新してください",
			want:    true,
		},
		{
			name:    "file ref without edit verb",
			message: "README.md の内容を教えて",
			want:    false,
		},
		{
			name:    "edit verb without file ref",
			message: "変更してほしいです",
			want:    false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isCodeEditRequest(strings.ToLower(tt.message))
			if got != tt.want {
				t.Fatalf("isCodeEditRequest(%q) = %v, want %v", tt.message, got, tt.want)
			}
		})
	}
}

func TestRuleDictionary_Match_WildKeywords(t *testing.T) {
	tests := []struct {
		name    string
		message string
	}{
		{
			name:    "物語生成",
			message: "星を拾った少女の短い物語を生成して",
		},
		{
			name:    "画像プロンプト生成",
			message: "森の魔女の画像プロンプトを作って",
		},
		{
			name:    "画像生成",
			message: "RenCrow_ImageでMioの画像生成をして",
		},
		{
			name:    "画像検索",
			message: "参考にする画像検索をして",
		},
		{
			name:    "画像解析",
			message: "添付画像を解析して、写っている内容を説明して",
		},
		{
			name:    "画像分析",
			message: "この写真を分析して",
		},
		{
			name:    "スクショ解析",
			message: "このスクショを解析して",
		},
		{
			name:    "創作用の画像解析",
			message: "このスクショから雰囲気・構図・衣装・質感を抽出して",
		},
	}

	dict := NewRuleDictionary()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testTask := newRoutingTurnInput(t, tt.message, "line", "U123")

			route, confidence, matched := dict.Match(testTask)

			if !matched {
				t.Fatal("Should match wild creative keywords")
			}
			if route != routing.RouteWILD {
				t.Fatalf("Expected route WILD, got %s", route)
			}
			if confidence <= 0.7 {
				t.Fatalf("Expected high confidence (>0.7), got %f", confidence)
			}
		})
	}
}

func TestRuleDictionary_Match_PlanKeywords(t *testing.T) {
	tests := []struct {
		name    string
		message string
	}{
		{
			name:    "計画を立てて",
			message: "この機能の実装計画を立てて",
		},
		{
			name:    "プランニング",
			message: "プランニングしてください",
		},
		{
			name:    "設計して",
			message: "この機能を設計して",
		},
	}

	dict := NewRuleDictionary()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testTask := newRoutingTurnInput(t, tt.message, "line", "U123")

			route, confidence, matched := dict.Match(testTask)

			if !matched {
				t.Error("Should match plan-related keywords")
			}

			if route != routing.RoutePLAN {
				t.Errorf("Expected route PLAN, got '%s'", route)
			}

			if confidence <= 0.7 {
				t.Errorf("Expected high confidence (>0.7), got %f", confidence)
			}
		})
	}
}

func TestRuleDictionary_Match_AnalyzeKeywords(t *testing.T) {
	tests := []struct {
		name    string
		message string
	}{
		{
			name:    "分析して",
			message: "このコードを分析して",
		},
		{
			name:    "調査して",
			message: "このエラーを調査して",
		},
		{
			name:    "解析して",
			message: "このログを解析して",
		},
	}

	dict := NewRuleDictionary()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testTask := newRoutingTurnInput(t, tt.message, "line", "U123")

			route, confidence, matched := dict.Match(testTask)

			if !matched {
				t.Error("Should match analyze-related keywords")
			}

			if route != routing.RouteANALYZE {
				t.Errorf("Expected route ANALYZE, got '%s'", route)
			}

			if confidence <= 0.7 {
				t.Errorf("Expected high confidence (>0.7), got %f", confidence)
			}
		})
	}
}

func TestRuleDictionary_Match_OpsKeywords(t *testing.T) {
	tests := []struct {
		name    string
		message string
	}{
		{
			name:    "実行して",
			message: "このスクリプトを実行して",
		},
		{
			name:    "起動して",
			message: "サーバーを起動して",
		},
		{
			name:    "デプロイして",
			message: "本番環境にデプロイして",
		},
	}

	dict := NewRuleDictionary()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testTask := newRoutingTurnInput(t, tt.message, "line", "U123")

			route, confidence, matched := dict.Match(testTask)

			if !matched {
				t.Error("Should match ops-related keywords")
			}

			if route != routing.RouteOPS {
				t.Errorf("Expected route OPS, got '%s'", route)
			}

			if confidence <= 0.7 {
				t.Errorf("Expected high confidence (>0.7), got %f", confidence)
			}
		})
	}
}

func TestRuleDictionary_Match_ResearchKeywords(t *testing.T) {
	dict := NewRuleDictionary()

	// 「調べて」「検索して」はChatのWeb検索で即答するためルール辞書から除外
	// → マッチしない（ルータがCHATにフォールバックする）
	t.Run("調べて_はルール辞書でマッチしない", func(t *testing.T) {
		testTask := newRoutingTurnInput(t, "この技術について調べて", "line", "U123")
		_, _, matched := dict.Match(testTask)
		if matched {
			t.Error("「調べて」はChatのWeb検索で処理するためルール辞書でマッチすべきでない")
		}
	})

	t.Run("検索して_はルール辞書でマッチしない", func(t *testing.T) {
		testTask := newRoutingTurnInput(t, "最新の情報を検索して", "line", "U123")
		_, _, matched := dict.Match(testTask)
		if matched {
			t.Error("「検索して」はChatのWeb検索で処理するためルール辞書でマッチすべきでない")
		}
	})

	// 「リサーチして」は深い調査タスクとしてRESEARCHにルーティング
	t.Run("リサーチして_はRESEARCHにマッチする", func(t *testing.T) {
		testTask := newRoutingTurnInput(t, "競合をリサーチして", "line", "U123")
		route, confidence, matched := dict.Match(testTask)
		if !matched {
			t.Error("「リサーチして」はRESEARCHキーワードにマッチすべき")
		}
		if route != routing.RouteRESEARCH {
			t.Errorf("Expected route RESEARCH, got '%s'", route)
		}
		if confidence <= 0.7 {
			t.Errorf("Expected high confidence (>0.7), got %f", confidence)
		}
	})
}

func TestRuleDictionary_Match_Code3Keywords(t *testing.T) {
	tests := []struct {
		name    string
		message string
	}{
		{
			name:    "Chrome操作",
			message: "Chromeでページを開いてデータを取得して",
		},
		{
			name:    "ブラウザ操作",
			message: "ブラウザで検索結果を取得して",
		},
		{
			name:    "画面操作",
			message: "画面操作でフォームに入力して",
		},
		{
			name:    "スクレイピング",
			message: "このサイトをスクレイピングして",
		},
		{
			name:    "Webを操作",
			message: "Webを操作してデータ収集して",
		},
		{
			name:    "chrome小文字",
			message: "chromeを使ってログインして",
		},
	}

	dict := NewRuleDictionary()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testTask := newRoutingTurnInput(t, tt.message, "line", "U123")

			route, confidence, matched := dict.Match(testTask)

			if !matched {
				t.Error("Should match code3-related keywords")
			}

			if route != routing.RouteCODE3 {
				t.Errorf("Expected route CODE3, got '%s'", route)
			}

			if confidence <= 0.7 {
				t.Errorf("Expected high confidence (>0.7), got %f", confidence)
			}
		})
	}
}

func TestRuleDictionary_Match_MultipleKeywords(t *testing.T) {
	dict := NewRuleDictionary()

	// 複数のキーワードが含まれる場合、最初にマッチしたものを返す
	testTask := newRoutingTurnInput(t, "このコードを分析して実装して", "line", "U123")

	route, confidence, matched := dict.Match(testTask)

	if !matched {
		t.Error("Should match when multiple keywords present")
	}

	// どちらかにマッチすればOK（最初にマッチしたものが返される）
	if route != routing.RouteANALYZE && route != routing.RouteCODE2 {
		t.Errorf("Expected route ANALYZE or CODE2, got '%s'", route)
	}

	if confidence <= 0.7 {
		t.Errorf("Expected high confidence (>0.7), got %f", confidence)
	}
}
