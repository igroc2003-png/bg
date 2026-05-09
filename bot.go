package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"log"
	//"net/http"
	"time"
	//"io"
	"strconv"
	"regexp"

	//"github.com/PuerkitoBio/goquery"

	maxbot "github.com/max-messenger/max-bot-api-client-go"
	"github.com/max-messenger/max-bot-api-client-go/schemes"
	_ "github.com/mattn/go-sqlite3"
)


//==============Глобальные переменные
const adminID int64 = 200686820
var zakupkiToken string
var lastActivity = make(map[int64]int64)


const (
	StatusNew        = "new"
	StatusWork       = "in_progress"
	StatusApproved   = "approved"
	StatusRejected   = "rejected"
	StatusCancelled  = "cancelled"
)

type UserState struct {
    ChatID int64

    // анкета
    Name    string
    Gender  string
	Organization string
    INN     string
    Phone   string
    
	Photo    *schemes.PhotoTokens
	PhotoURL string
	
	Role string // "user", "manager", "admin"

    
	EditField string
	
	LawType string //закон
	Step          string
	RequestNumber string
	Tender *Tender 
	
	EditRequestID int
	EditRequestField string
	
	
}

type Tender struct {
	Title           string
	Price           string
	Customer        string
	CustomerAddress string
	Status          string
	Number          string
	Region          string
}

type Request struct {
	ID            int
	UserID        int64
	ManagerID     sql.NullInt64
	Law           string
	Number        string
	Title         string
	Customer      string
	Price         string
	Address       string
	GuaranteeSum  string
	Deadline      string
	Status        string
}



type Stats struct {
	UsersTotal int
	Males      int
	Females    int
	
	Online     int
	usersOnline    int
	managersOnline int
	adminsOnline int
}

var db *sql.DB
var users = make(map[int64]*UserState)

//для ссылки макс
//var maxRegex = regexp.MustCompile(`https://max\.ru/u/[^\s]+`)

var tenderCache = map[string]*Tender{}

var price string


func formatLaw(law string) string {
	switch law {
	case "44":
		return "📘 <b>44-ФЗ</b>"
	case "223":
		return "📗 <b>223-ФЗ</b>"
	case "615":
		return "🏗 <b>ПП РФ 615</b>"
	default:
		return "📚 <b>" + law + "</b>"
	}
}



func sendMessage(ctx context.Context, api *maxbot.Api, chatID int64, text string) {
	msg := maxbot.NewMessage().
		SetChat(chatID).
		SetText(text).
		SetFormat("html")

	err := api.Messages.Send(ctx, msg)
	if err != nil {
		fmt.Println("SEND ERROR:", err)
	}
}





func main() {
	ctx := context.Background()

    token := "f9LHodD0cOIybjHaIz-5mh2cVx7vh9_jrB7eb1XWmgKlm-AEUQaSAJcM9cwB6fN1sCEtO_LIuo2KhG-ydmo7" //рабочий
	//token := "f9LHodD0cOLnPVhdWZJf_f5Yl3F5KPJbHsjJg5mErrxLj51fXXPpEMK8DDne3oRIvDgHFQiSJxIJqm1JuaTO" //тест

	api, err := maxbot.New(token)
	if err != nil {
		panic(err)
	}

	initDB()
	defer db.Close()

    go startActivityUpdater() // проверка онлайн

	fmt.Println("🚀 Бот запущен")

	for upd := range api.GetUpdates(ctx) {

		switch u := upd.(type) {

		// ================= СТАРТ БОТА =================
		case *schemes.BotStartedUpdate:
			chatID := u.ChatId
	        sendWelcome(api, ctx, chatID)
		// ================= СООБЩЕНИЯ =================
		case *schemes.MessageCreatedUpdate:

			chatID := u.Message.Recipient.ChatId
			text := u.Message.Body.Text

			if text == "/start" {
				sendWelcome(api, ctx, chatID)
				continue
			}

			// 👇 ВАЖНО: передаем ВСЁ сообщение
			handleMessage(ctx, api, chatID, text, u.Message)

			continue

		// ================= КНОПКИ =================
		case *schemes.MessageCallbackUpdate:
			chatID := u.Message.Recipient.ChatId
			payload := u.Callback.Payload
			if payload == "start" {
				sendWelcome(api, ctx, chatID)
			}
		    handleCallback(ctx, api, chatID, payload)
		}
	}
}




//=====================Колбеки	
func handleCallback(ctx context.Context, api *maxbot.Api, chatID int64, payload string) {

	//обновление онлайн
	updateLastActivity(chatID)
	
	state := users[chatID]
	if state == nil {
		state = &UserState{ChatID: chatID}
		users[chatID] = state
	}

	// =========================================
	// 🔥 1. ЗАЯВКИ req_*
	// =========================================
	if strings.HasPrefix(payload, "req_") {

		parts := strings.Split(payload, ":")
		if len(parts) != 2 {
			sendMessage(ctx, api, chatID, "❌ Ошибка payload")
			return
		}

		action := parts[0]
		reqIDStr := parts[1]

		switch action {

		case "req_take":

			res, err := db.Exec(`
				UPDATE requests
				SET request_status='in_progress',
					manager_id=?,
					updated_at=CURRENT_TIMESTAMP
				WHERE id=?
				  AND request_status='new'
				  AND manager_id IS NULL
			`, chatID, reqIDStr)

			if err != nil {
				sendMessage(ctx, api, chatID, "❌ ошибка базы")
				return
			}

			affected, _ := res.RowsAffected()

			if affected == 0 {
				sendMessage(ctx, api, chatID, "⚠️ Уже взята другим менеджером")
				return
			}

			sendMessage(ctx, api, chatID, "🟡 Взято в работу")
			handleAllRequests(ctx, api, chatID, []string{"in_progress"})
			return

		case "req_approve":
			reqIDStr := strings.TrimPrefix(payload, "req_approve:")
			reqID, err := strconv.Atoi(reqIDStr)
			if err != nil {
				sendMessage(ctx, api, chatID, "❌ неверный ID")
				return
			}

			state := users[chatID]
			state.EditRequestID = reqID
			state.EditField = "agent_reward"
			state.Step = "fill_value"

			sendMessage(ctx, api, chatID, "💰 Введите вознаграждение агента")
			return

		case "req_reject":
			_, err := db.Exec(`
				UPDATE requests 
				SET request_status='rejected', updated_at=CURRENT_TIMESTAMP 
				WHERE id=?`, reqIDStr)

			if err != nil {
				sendMessage(ctx, api, chatID, "❌ Ошибка при отклонении")
				return
			}

			sendMessage(ctx, api, chatID, "❌ Отклонено")
			handleAllRequests(ctx, api, chatID, []string{"new", "in_progress", "rejected"})
			return

		case "req_cancel":

			_, err := db.Exec(`
				UPDATE requests 
				SET request_status='cancelled',
					manager_id = NULL,
					updated_at=CURRENT_TIMESTAMP 
				WHERE id=?
			`, reqIDStr)

			if err != nil {
				sendMessage(ctx, api, chatID, "❌ ошибка отмены")
				return
			}

			sendMessage(ctx, api, chatID, "🚫 Отменено")

			sendMainMenu(ctx, api, chatID)
			return

		case "req_restore":

			// =========================
			// грузим заявку
			// =========================
			var reward float64
			var managerID int64

			err := db.QueryRow(`
				SELECT agent_reward, manager_id
				FROM requests
				WHERE id = ?
			`, reqIDStr).Scan(&reward, &managerID)

			if err != nil {
				sendMessage(ctx, api, chatID, "❌ заявка не найдена")
				return
			}

			month := time.Now().Format("2006-01")

			// =========================
			// уменьшаем финансы
			// =========================
			_, err = db.Exec(`
				UPDATE manager_finance
				SET
					approved_requests = approved_requests - 1,
					total_profit = total_profit - ?
				WHERE manager_id = ?
				AND month = ?
			`, reward, managerID, month)

			if err != nil {
				fmt.Println("FINANCE RESTORE ERROR:", err)
			}

			// =========================
			// читаем актуальные финансы
			// =========================
			var totalProfit float64
			var percent float64

			err = db.QueryRow(`
				SELECT total_profit, manager_percent
				FROM manager_finance
				WHERE manager_id = ?
				AND month = ?
			`, managerID, month).Scan(&totalProfit, &percent)

			if err == nil {

				salary := totalProfit * percent / 100.0

				_, _ = db.Exec(`
					UPDATE manager_finance
					SET manager_salary = ?
					WHERE manager_id = ?
					AND month = ?
				`, salary, managerID, month)
			}

			// =========================
			// возвращаем заявку в работу
			// =========================
			_, err = db.Exec(`
				UPDATE requests
				SET
					request_status='in_progress',
					agent_reward = NULL,
					updated_at=CURRENT_TIMESTAMP
				WHERE id=?
			`, reqIDStr)

			if err != nil {
				sendMessage(ctx, api, chatID, "❌ ошибка восстановления")
				return
			}

			sendMessage(ctx, api, chatID, "♻️ Возвращена в работу")

			handleAllRequests(ctx, api, chatID, []string{"in_progress"})
			return

		case "req_restore_work":
			_, err := db.Exec(`
				UPDATE requests 
				SET request_status='in_progress', updated_at=CURRENT_TIMESTAMP 
				WHERE id=?`, reqIDStr)

			if err != nil {
				sendMessage(ctx, api, chatID, "❌ Ошибка базы")
				return
			}

			sendMessage(ctx, api, chatID, "♻️ Возвращено в работу")
			handleAllRequests(ctx, api, chatID, []string{"rejected"})
			return
			
		case "req_fill":
			reqID, err := strconv.Atoi(parts[1])
			if err != nil {
				sendMessage(ctx, api, chatID, "❌ ошибка ID")
				return
			}
			req, err := loadRequest(db, reqID)
			if err != nil {
				sendMessage(ctx, api, chatID, "❌ заявка не найдена")
				return
			}
			text := buildRequestFillText(req, true)
			msg := maxbot.NewMessage().
				SetChat(chatID).
				SetFormat("html").
				SetText(text)
			msg.AddKeyboard(buildFillRequestKeyboard(api, reqID))
			api.Messages.Send(ctx, msg)
			return



	case "req_manager":

		var managerID sql.NullInt64

		err := db.QueryRow(`
			SELECT manager_id
			FROM requests
			WHERE id = ?
		`, reqIDStr).Scan(&managerID)

		if err != nil {
			sendMessage(ctx, api, chatID, "❌ заявка не найдена")
			return
		}

		// 👇 менеджер ещё не назначен
		if !managerID.Valid || managerID.Int64 == 0 {

			sendMessage(ctx, api, chatID, "👤 Менеджер ещё не назначен")
			return
		}

		profile, err := loadUser(db, managerID.Int64)

		if err != nil || profile == nil {
			sendMessage(ctx, api, chatID, "❌ профиль менеджера не найден")
			return
		}

		sendProfile(ctx, api, chatID, profile)
		return



			
			
		}
		return


	}
	// =========================================
	// 🔥 2. PREFIX (динамические кнопки)
	// =========================================

	if strings.HasPrefix(payload, "fill_field:") {

		parts := strings.Split(payload, ":")
		if len(parts) != 3 {
			sendMessage(ctx, api, chatID, "❌ неверный формат fill")
			return
		}

		reqIDStr := parts[1]
		field := parts[2]

		reqID, err := strconv.Atoi(reqIDStr)
		if err != nil {
			sendMessage(ctx, api, chatID, "❌ неверный ID заявки")
			return
		}

		state := users[chatID]

		state.EditRequestID = reqID
		state.EditField = field
		state.Step = "fill_value"

		var label string

		switch field {
		case "title":
			label = "📄 Введите название"
		case "price":
			label = "💰 Введите цену"
		case "address":
			label = "📍 Введите адрес"
		case "region":
			label = "🌍 Введите регион"
		case "customer":
			label = "🏢 Введите заказчика"
		default:
			label = "✏️ Введите значение"
		}

		sendMessage(ctx, api, chatID, label)
		return
	}



	if strings.HasPrefix(payload, "finance_month:") {

		month := strings.TrimPrefix(payload, "finance_month:")

		handleManagerFinance(ctx, api, chatID, month)
		return
	}



	if strings.HasPrefix(payload, "user_profile:") {

		idStr := strings.TrimPrefix(payload, "user_profile:")

		userID, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			sendMessage(ctx, api, chatID, "❌ неверный ID")
			return
		}

		profile, err := loadUser(db, userID)

		if err != nil {
			if err == sql.ErrNoRows {
				sendMessage(ctx, api, chatID, "❌ пользователь не найден")
			} else {
				sendMessage(ctx, api, chatID, "❌ ошибка загрузки профиля")
			}
			return
		}

		sendProfile(ctx, api, chatID, profile)
		return
	}







	if strings.HasPrefix(payload, "fill_done:") {

		idStr := strings.TrimPrefix(payload, "fill_done:")
		reqID, _ := strconv.Atoi(idStr)

		// можно обновить статус (если нужно)
		_, err := db.Exec(`
			UPDATE requests 
			SET request_status='in_progress', updated_at=CURRENT_TIMESTAMP 
			WHERE id=?`, reqID)

		if err != nil {
			sendMessage(ctx, api, chatID, "❌ ошибка обновления")
			return
		}

		sendMessage(ctx, api, chatID, "✅ Заявка заполнена")

		// возвращаем список заявок
		handleAllRequests(ctx, api, chatID, []string{"in_progress"})
		return
	}


	if strings.HasPrefix(payload, "set_manager:") {
		id := strings.TrimPrefix(payload, "set_manager:")

		db.Exec(`UPDATE users SET role='manager' WHERE user_id=?`, id)

		sendMessage(ctx, api, chatID, "✅ Назначен менеджером")

		handleAdminUsers(ctx, api, chatID)
		return
	}

	if strings.HasPrefix(payload, "remove_manager:") {
		id := strings.TrimPrefix(payload, "remove_manager:")

		db.Exec(`UPDATE users SET role='user' WHERE user_id=?`, id)

		sendMessage(ctx, api, chatID, "🔴 Снят менеджер")

		handleAdminUsers(ctx, api, chatID)
		return
	}


    // =========================
    // 💸 FINANCE PAID (ВАЖНО)
    // =========================
    if strings.HasPrefix(payload, "finance_paid:") {

        parts := strings.Split(payload, ":")
        if len(parts) != 3 {
            sendMessage(ctx, api, chatID, "❌ неверный формат")
            return
        }

        managerID, err := strconv.ParseInt(parts[1], 10, 64)
        month := parts[2]

        if err != nil {
            sendMessage(ctx, api, chatID, "❌ неверный managerID")
            return
        }

  
        _, err = db.Exec(`
            UPDATE manager_finance
            SET is_paid = 1,
                updated_at = CURRENT_TIMESTAMP
            WHERE manager_id = ? AND month = ?
        `, managerID, month)

        if err != nil {
            //fmt.Println("❌ PAYMENT ERROR:", err)
            sendMessage(ctx, api, chatID, "❌ ошибка выплаты")
            return
        }

        sendMessage(ctx, api, chatID, "✅ Выплата подтверждена")

        // обновляем экран зарплат
        handleManagersSalary(ctx, api, chatID, month)
        return
    }

	// =========================================
	// 🔥 3. ОБЫЧНЫЕ КНОПКИ
	// =========================================
	//fmt.Println("📦 CALLBACK:", payload)

	

	switch payload {

	// ===== ПРОФИЛЬ =====
	case "start_profile":
		state.Step = "waiting_name"
		sendMessage(ctx, api, chatID, "👤 Как тебя зовут?")
		return
		
	case "edit_gender":

		kb := api.Messages.NewKeyboardBuilder()

		kb.AddRow().
			AddCallback("👨 Мужской", schemes.POSITIVE, "edit_gender_male").
			AddCallback("👩 Женский", schemes.POSITIVE, "edit_gender_female")

		msg := maxbot.NewMessage().
			SetChat(chatID).
			SetText("Выберите пол:").
			AddKeyboard(kb)

		api.Messages.Send(ctx, msg)
		return
		
	case "edit_gender_male":
		state.Gender = "М"
		saveUser(db, state)
		sendMessage(ctx, api, chatID, "✅ Пол обновлён")
		profile, _ := loadUser(db, chatID)
		sendProfile(ctx, api, chatID, profile)
		return

	case "edit_gender_female":
		state.Gender = "Ж"
		saveUser(db, state)

		sendMessage(ctx, api, chatID, "✅ Пол обновлён")
		sendEditMenu(ctx, api, chatID)
		return

	case "gender_male":
		//fmt.Println("👨 gender male")
		state.Gender = "М"
		state.Step = "waiting_company"

		sendMessage(ctx, api, chatID, "🏢 Введите организацию:")
		return

	case "gender_female":
		//fmt.Println("👩 gender female")
		state.Gender = "Ж"
		state.Step = "waiting_company"

		sendMessage(ctx, api, chatID, "🏢 Введите организацию:")
		return

	case "profile":
		profile, _ := loadUser(db, chatID)
		sendProfile(ctx, api, chatID, profile)
		return
		
	case "manager_profile":

		// 1. ищем последнюю заявку пользователя
		var managerID sql.NullInt64

		err := db.QueryRow(`
			SELECT manager_id
			FROM requests
			WHERE user_id = ?
			AND manager_id IS NOT NULL
			ORDER BY id DESC
			LIMIT 1
		`, chatID).Scan(&managerID)

		if err != nil && err != sql.ErrNoRows {
			sendMessage(ctx, api, chatID, "❌ ошибка поиска менеджера")
			return
		}

		// 2. если нет менеджера
		if !managerID.Valid {
			sendMessage(ctx, api, chatID, "👤 Менеджер ещё не назначен")
			return
		}

		// 3. грузим менеджера (ВАЖНО: НЕ chatID)
		profile, err := loadUser(db, managerID.Int64)
		if err != nil || profile == nil {
			sendMessage(ctx, api, chatID, "❌ профиль менеджера не найден")
			return
		}

		// 4. показываем профиль менеджера
		sendProfile(ctx, api, chatID, profile)
		return
		

	



	case "edit_profile":
		profile, _ := loadUser(db, chatID)
		// 🔒 защита
		if profile.ChatID != chatID {
			sendMessage(ctx, api, chatID, "❌ Нельзя редактировать чужой профиль")
			return
		}
		users[chatID] = profile
		profile.Step = "edit_menu"
		sendEditMenu(ctx, api, chatID)
		return

	case "edit_name":
		state.EditField = "name"
		sendMessage(ctx, api, chatID, "Введите имя:")
		return

	case "edit_org":
		state.EditField = "org"
		sendMessage(ctx, api, chatID, "Введите организацию:")
		return

	case "edit_inn":
		state.EditField = "inn"
		sendMessage(ctx, api, chatID, "Введите ИНН:")
		return

	case "edit_phone":
		state.EditField = "phone"
		sendMessage(ctx, api, chatID, "Введите телефон:")
		return
		
	case "edit_photo":
		state.Step = "waiting_photo"
		sendMessage(ctx, api, chatID, "📸 Отправьте фото профиля")
		return

	case "edit_done":
		sendProfile(ctx, api, chatID, state)
		return

	// ===== МЕНЮ =====
	case "main_menu", "back_to_menu":
		sendMainMenu(ctx, api, chatID)
		return

	// ===== ЗАЯВКИ =====
	case "create_request":
		sendLawSelect(ctx, api, chatID)
		return

	case "law_44", "law_223", "law_615":
		state.LawType = strings.TrimPrefix(payload, "law_")
		state.Step = "req_number"
		sendMessage(ctx, api, chatID, "Введите номер закупки:")
		return

	case "request_submit":
		saveRequest(ctx, api, chatID, state)
		
		sendMainMenu(ctx, api, chatID)
		return

	// ===== МОИ ЗАЯВКИ =====
	case "my_requests":
		sendMainMenu(ctx, api, chatID)
		return

	case "my_requests_active":
		handleAllRequests(ctx, api, chatID, []string{"new"})
		return
	
	case "my_requests_work":
		handleAllRequests(ctx, api, chatID, []string{"in_progress"})
		return
	
	case "my_requests_approved":
		handleAllRequests(ctx, api, chatID, []string{"approved"})
		return

	case "my_requests_rejected":
		handleAllRequests(ctx, api, chatID, []string{"rejected"})
		return

	case "my_requests_cancelled":
		handleAllRequests(ctx, api, chatID, []string{"cancelled"})
		return

	// ===== АДМИНКА =====
	case "admin_panel":
		showAdmin(ctx, api, chatID)
		return

	case "admin_users":
		handleAdminUsers(ctx, api, chatID)
		return

	case "admin_manager":
		showManagerPanel(ctx, api, chatID)
		return






    // ========== меню менеджера
	case "new_requests":
		role := getUserRole(chatID)
		if role != "manager" && role != "admin" {
			sendMessage(ctx, api, chatID, "❌ Нет доступа")
			return
		}

		handleAllRequests(ctx, api, chatID, []string{"new"})
		return

	case "in_progress":
		handleAllRequests(ctx, api, chatID, []string{"in_progress"})
		return

	case "approved_requests":
		handleAllRequests(ctx, api, chatID, []string{"approved"})
		return

	case "rejected_requests":
		handleAllRequests(ctx, api, chatID, []string{"rejected"})
		return

	
	case "edit_number":

		state.RequestNumber = ""
		state.Tender = nil
		state.Step = "req_number"

		sendMessage(ctx, api, chatID,
			fmt.Sprintf(
				"%s\n✏️ Введите новый номер закупки",
				formatLaw(state.LawType),
			),
		)
		return
	
		
	case "finance_salary":
		showFinanceMonths(ctx, api, chatID)
		return
		
		
	case "finance_back":
		showFinanceMonths(ctx, api, chatID)
		return	

	case "admin_manager_salary":
		month := time.Now().Format("2006-01")
		handleManagersSalary(ctx, api, chatID, month)
		return

	case "manager_payment_info":
		showManagerPaymentInfo(ctx, api, chatID)
		return
		
	case "edit_bank":

		state := users[chatID]

		state.Step = "edit_payment"
		state.EditField = "bank_name"

		sendMessage(ctx, api, chatID, "🏦 Введите название банка")

		return

	case "edit_card":

		state := users[chatID]

		state.Step = "edit_payment"
		state.EditField = "card_number"

		sendMessage(ctx, api, chatID, "💳 Введите номер карты")

		return

	case "edit_sbp":

		state := users[chatID]

		state.Step = "edit_payment"
		state.EditField = "sbp_phone"

		sendMessage(ctx, api, chatID, "📱 Введите номер телефона СБП")

		return
		
	default:



    fmt.Println("❌ НЕ ОБРАБОТАН:", payload)
	

	}	
	
	


	
	
	
//для теста

switch payload {

case "admin_admin_test":
	db.Exec(`UPDATE users SET role='admin' WHERE user_id=?`, chatID)
	sendMessage(ctx, api, chatID, "👑 Ты теперь ADMIN")
	return

case "admin_manager_test":
	db.Exec(`UPDATE users SET role='manager' WHERE user_id=?`, chatID)
	sendMessage(ctx, api, chatID, "🧑‍💼 Ты теперь MANAGER")
	return

case "admin_user_test":
	db.Exec(`UPDATE users SET role='user' WHERE user_id=?`, chatID)
	sendMessage(ctx, api, chatID, "👤 Ты теперь USER")
	return
}
	
	
	
	
	
}//конец колбеков

func handleAllRequests(ctx context.Context, api *maxbot.Api, chatID int64, statuses []string) {

	role := getUserRole(chatID)

	baseQuery := `
		SELECT id
		FROM requests
		WHERE 1=1
	`

	var args []interface{}

	// =========================
	// 🔐 ROLE FILTER (ОБЯЗАТЕЛЬНО ВСЕГДА)
	// =========================
	switch role {

	case "user":
		baseQuery += " AND user_id = ?"
		args = append(args, chatID)

	case "manager":
		isNewFilter := false
		for _, s := range statuses {
			if s == "new" {
				isNewFilter = true
				break
			}
		}
		if isNewFilter {
			baseQuery += " AND manager_id IS NULL"
		} else {
			baseQuery += " AND manager_id = ?"
			args = append(args, chatID)
		}

	case "admin":
		// без фильтра — НО ЯВНО
		baseQuery += " AND 1=1"
	}

	// =========================
	// 📌 STATUS FILTER (ЧИСТЫЙ IN)
	// =========================
	if len(statuses) > 0 {

		placeholders := []string{}

		for _, s := range statuses {
			placeholders = append(placeholders, "?")
			args = append(args, s)
		}

		baseQuery += " AND request_status IN (" + strings.Join(placeholders, ",") + ")"
	}

	baseQuery += " ORDER BY id DESC"

	rows, err := db.Query(baseQuery, args...)
	if err != nil {
		fmt.Println("❌ QUERY ERROR:", err)
		sendMessage(ctx, api, chatID, "❌ ошибка загрузки")
		return
	}
	defer rows.Close()

	count := 0

	for rows.Next() {

		var id int
		rows.Scan(&id)

		req, err := loadRequest(db, id)
		if err != nil {
			continue
		}

		gender := ""
		db.QueryRow("SELECT gender FROM users WHERE user_id = ?", req.UserID).Scan(&gender)

		text := buildRequestFillText(req, false)

		msg := maxbot.NewMessage().
			SetChat(chatID).
			SetFormat("html").
			SetText(text)

		kb := buildRequestKeyboard(api, role, req.Status, req.ID, req.UserID, gender)
		msg.AddKeyboard(kb)

		api.Messages.Send(ctx, msg)

		count++
	
	}

	if count == 0 {
		sendMessage(ctx, api, chatID, "📭 Нет заявок")
		return
	}

	sendMainMenu(ctx, api, chatID)
}







//зарплата
func handleManagerFinance(
	ctx context.Context,
	api *maxbot.Api,
	chatID int64,
	month string,
) {

	type stats struct {
		total     int
		approved  int
		rejected  int
		profit    float64
		percent   float64
	}

	var s stats

	// =========================
	// 📊 СЧЁТЧИКИ ИЗ requests
	// =========================
	err := db.QueryRow(`
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN request_status = 'approved' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN request_status = 'rejected' THEN 1 ELSE 0 END), 0)
		FROM requests
		WHERE manager_id = ?
		AND strftime('%Y-%m', updated_at) = ?
	`,
		chatID,
		month,
	).Scan(
		&s.total,
		&s.approved,
		&s.rejected,
	)

	if err != nil {
		fmt.Println("STATS ERROR:", err)
		sendMessage(ctx, api, chatID, "❌ ошибка статистики")
		return
	}

	// =========================
	// 💰 ПРИБЫЛЬ
	// =========================
	err = db.QueryRow(`
		SELECT
			COALESCE(SUM(agent_reward), 0)
		FROM requests
		WHERE manager_id = ?
		AND request_status = 'approved'
		AND strftime('%Y-%m', updated_at) = ?
	`,
		chatID,
		month,
	).Scan(&s.profit)

	if err != nil {
		fmt.Println("PROFIT ERROR:", err)
		s.profit = 0
	}

	// =========================
	// 📈 % комиссии
	// =========================
	err = db.QueryRow(`
		SELECT manager_percent
		FROM manager_finance
		WHERE manager_id = ?
		AND month = ?
	`,
		chatID,
		month,
	).Scan(&s.percent)

	if err != nil {
		s.percent = 10
	}

	// =========================
	// 💰 зарплата
	// =========================
	salary := s.profit * s.percent / 100.0

	// =========================
	// вывод
	// =========================
	text := fmt.Sprintf(
		"💰<b> Финансы за %s</b>\n\n"+
			"📊 Всего заявок: %d\n"+
			"✅ Одобрено: %d\n"+
			"❌ Отклонено: %d\n\n"+
			"💵 Общая прибыль: %.2f ₽\n"+
			"📈 %% комиссии: %.2f%%\n"+
			"💰 Зарплата: %.2f ₽",
		month,
		s.total,
		s.approved,
		s.rejected,
		s.profit,
		s.percent,
		salary,
	)

		kb := api.Messages.NewKeyboardBuilder()

		kb.AddRow().
			AddCallback("⬅️ Назад", schemes.NEGATIVE, "finance_back").
			AddCallback("🏠 Меню", schemes.POSITIVE, "main_menu")

		msg := maxbot.NewMessage().
			SetChat(chatID).
			SetText(text).
			SetFormat("html").
			AddKeyboard(kb)

		api.Messages.Send(ctx, msg)

}



func showFinanceMonths(ctx context.Context, api *maxbot.Api, chatID int64) {

	rows, err := db.Query(`
		SELECT DISTINCT strftime('%Y-%m', updated_at) as month
		FROM requests
		WHERE manager_id = ?
		ORDER BY month DESC
	`, chatID)

	if err != nil {
		sendMessage(ctx, api, chatID, "❌ ошибка загрузки финансов")
		return
	}

	defer rows.Close()

	kb := api.Messages.NewKeyboardBuilder()

	hasRows := false

	for rows.Next() {

		hasRows = true

		var month string
		rows.Scan(&month)

		kb.AddRow().
			AddCallback(
				"📅 "+month,
				schemes.DEFAULT,
				"finance_month:"+month,
			)
	}

	if !hasRows {
		sendMessage(ctx, api, chatID, "💰 Финансов пока нет")
		return
	}

	kb.AddRow().
		AddCallback("🏠 Меню", schemes.POSITIVE, "main_menu")

	msg := maxbot.NewMessage().
		SetChat(chatID).
		SetText("💰 Выберите месяц").
		AddKeyboard(kb)

	api.Messages.Send(ctx, msg)
}

func handleManagersSalary(ctx context.Context, api *maxbot.Api, chatID int64, month string) {

	rows, err := db.Query(`
		SELECT
			u.user_id,
			u.name,

			COALESCE(f.approved_requests, 0),
			COALESCE(f.total_profit, 0),
			COALESCE(f.manager_salary, 0),
			COALESCE(f.is_paid, 0),

			COALESCE(u.bank_name, ''),
			COALESCE(u.card_number, ''),
			COALESCE(u.sbp_phone, '')

		FROM users u

		LEFT JOIN manager_finance f
			ON f.manager_id = u.user_id
			AND f.month = ?

		WHERE u.role = 'manager'

		ORDER BY f.manager_salary DESC
	`, month)

	if err != nil {
		sendMessage(ctx, api, chatID, "❌ ошибка загрузки")
		return
	}

	defer rows.Close()

	kb := api.Messages.NewKeyboardBuilder()

	text := fmt.Sprintf(
		"💰 <b>Зарплаты менеджеров</b>\n📅 %s\n\n",
		month,
	)

	for rows.Next() {

		var managerID int64
		var name string

		var approved int
		var profit float64
		var salary float64
		var paid int

		var bank string
		var card string
		var phone string

		rows.Scan(
			&managerID,
			&name,
			&approved,
			&profit,
			&salary,
			&paid,
			&bank,
			&card,
			&phone,
		)

		status := "❌ Не выплачено"

		if paid == 1 {
			status = "✅ Выплачено"
		}

		text += fmt.Sprintf(
			"👤 <b>%s</b>\n"+
				"✅ Заявок: %d\n"+
				"💵 Прибыль: %.2f ₽\n"+
				"💰 К выплате: %.2f ₽\n"+
				"🏦 %s\n"+
				"💳 %s\n"+
				"📱 %s\n"+
				"%s\n\n",

			name,
			approved,
			profit,
			salary,
			bank,
			card,
			phone,
			status,
		)

		if paid == 0 {

			kb.AddRow().
				AddCallback("💸 Выплатить", schemes.POSITIVE, fmt.Sprintf("finance_paid:%d:%s", managerID, month))
		}
	}

	kb.AddRow().
		AddCallback("⬅️ Назад", schemes.NEGATIVE, "admin_panel")

	msg := maxbot.NewMessage().
		SetChat(chatID).
		SetFormat("html").
		SetText(text).
		AddKeyboard(kb)

	api.Messages.Send(ctx, msg)
}





func getManagerForUser(userID int64) (int64, error) {

	var managerID sql.NullInt64

	err := db.QueryRow(`
		SELECT manager_id
		FROM requests
		WHERE user_id = ?
		AND manager_id IS NOT NULL
		ORDER BY id DESC
		LIMIT 1
	`, userID).Scan(&managerID)

	if err != nil {
		if err == sql.ErrNoRows {
			return 0, nil
		}
		return 0, err
	}

	if !managerID.Valid {
		return 0, nil
	}

	return managerID.Int64, nil
}


func showManagerPaymentInfo(ctx context.Context, api *maxbot.Api, chatID int64) {

	var bank string
	var card string
	var phone string

	err := db.QueryRow(`
		SELECT
			COALESCE(bank_name, ''),
			COALESCE(card_number, ''),
			COALESCE(sbp_phone, '')
		FROM users
		WHERE user_id = ?
	`, chatID).Scan(
		&bank,
		&card,
		&phone,
	)

	if err != nil {
		sendMessage(ctx, api, chatID, "❌ ошибка загрузки")
		return
	}

	text := fmt.Sprintf(
		"💳 <b>Реквизиты для зарплаты</b>\n\n"+
			"🏦 Банк: %s\n"+
			"💳 Карта: %s\n"+
			"📱 СБП: %s",
		emptyOrDash(bank),
		emptyOrDash(card),
		emptyOrDash(phone),
	)

	kb := api.Messages.NewKeyboardBuilder()

	kb.AddRow().
		AddCallback("🏦 Изменить банк", schemes.DEFAULT, "edit_bank")

	kb.AddRow().
		AddCallback("💳 Изменить карту", schemes.DEFAULT, "edit_card")

	kb.AddRow().
		AddCallback("📱 Изменить СБП", schemes.DEFAULT, "edit_sbp")

	kb.AddRow().
		AddCallback("👍 Готово", schemes.NEGATIVE, "main_menu")

	msg := maxbot.NewMessage().
		SetChat(chatID).
		SetFormat("html").
		SetText(text).
		AddKeyboard(kb)

	api.Messages.Send(ctx, msg)
}

func emptyOrDash(v string) string {

	if strings.TrimSpace(v) == "" {
		return "—"
	}

	return v
}


func buildRequestKeyboard(api *maxbot.Api, role string, status string, id int, userID int64, gender string) *maxbot.Keyboard {

	kb := api.Messages.NewKeyboardBuilder()

	// =========================
	// ADMIN / MANAGER
	// =========================
	if role == "admin" || role == "manager" {

		if status == "new" {
			kb.AddRow().
				AddCallback("🟡 Взять", schemes.POSITIVE, fmt.Sprintf("req_take:%d", id))
		}

		if status == "in_progress" {


	nameIcon := "👤"

	if gender != "" {
		icon, _ := getGenderInfo(gender)
		nameIcon = icon
	}

			kb.AddRow().
				AddCallback("📝 Заполнить заявку", schemes.POSITIVE, fmt.Sprintf("req_fill:%d", id)).
				AddCallback(nameIcon+" Профиль заказчика", schemes.POSITIVE, fmt.Sprintf("user_profile:%d", userID))

			kb.AddRow().
				AddCallback("✅ Одобрить", schemes.POSITIVE,
					fmt.Sprintf("req_approve:%d", id)).
				AddCallback("❌ Отклонить", schemes.NEGATIVE,
					fmt.Sprintf("req_reject:%d", id))
		}

		if status == "approved" {
			kb.AddRow().
				AddCallback("🔄 В работу", schemes.DEFAULT, fmt.Sprintf("req_restore:%d", id))
		}

		if status == "rejected" {
			kb.AddRow().
				AddCallback("♻️ Вернуть", schemes.POSITIVE, fmt.Sprintf("req_restore_work:%d", id))
		}
	}

	// =========================
	// USER
	// =========================
	if role != "admin" && role != "manager" {

		if status == "new" || status == "in_progress" {
			fmt.Printf("BUTTON BUILD ID = %d\n", id)
			payload := fmt.Sprintf("req_manager:%d", id)

			kb.AddRow().
				AddCallback("👨‍💼 Менеджер", schemes.DEFAULT, payload)
						
			kb.AddRow().
				AddCallback("🚫 Отменить", schemes.NEGATIVE, fmt.Sprintf("req_cancel:%d", id))
		}
	}

	// =========================
	// CANCELLED
	// =========================
	if status == "cancelled" {
		kb.AddRow().
			AddCallback("♻️ Восстановить", schemes.POSITIVE, fmt.Sprintf("req_restore:%d", id))
	}

	// =========================
	// BACK BUTTON
	// =========================
	kb.AddRow().
		AddCallback("⬅️ Назад", schemes.DEFAULT, "my_requests")

	return kb
}






func handleAdminUsers(ctx context.Context, api *maxbot.Api, chatID int64) {

	rows, err := db.Query(`
		SELECT user_id, name, role, gender
		FROM users
		WHERE role = 'user'
		ORDER BY user_id DESC
		LIMIT 20
	`)
	if err != nil {
		sendMessage(ctx, api, chatID, "❌ ошибка загрузки пользователей")
		return
	}
	defer rows.Close()

	found := false

	for rows.Next() {

		found = true

		var id int64
		var name, role, gender string

		if err := rows.Scan(&id, &name, &role, &gender); err != nil {
			continue
		}

		icon, genderText := getGenderInfo(gender)

		text := fmt.Sprintf(
			"%s <b>%s</b>\n👤 %s\n🆔 %d\n🔑 %s",
			icon, name, genderText, id, role,
		)

		msg := maxbot.NewMessage().
			SetChat(chatID).
			SetText(text).
			SetFormat("html")

		// =========================
		// ✔ КНОПКИ
		// =========================
		kb := api.Messages.NewKeyboardBuilder()

		kb.AddRow().
			AddCallback(
				"👤 Профиль",
				schemes.DEFAULT,
				fmt.Sprintf("user_profile:%d", id),
			).
			AddCallback(
				"🟢 Сделать менеджером",
				schemes.POSITIVE,
				fmt.Sprintf("set_manager:%d", id),
			)

		kb.AddRow().
			AddCallback(
				"⬅ Назад",
				schemes.DEFAULT,
				"admin_panel",
			)

		msg.AddKeyboard(kb)

		api.Messages.Send(ctx, msg)
	}

	// =========================
	// ✔ ЕСЛИ ПУСТО
	// =========================
	if !found {
		sendMessage(ctx, api, chatID, "❌ пользователей нет")
		return
	}

	//fmt.Println("✔ users list sent")
}




func showManagerPanel(ctx context.Context, api *maxbot.Api, chatID int64) {

	rows, err := db.Query(`
		SELECT user_id, name, role
		FROM users
		WHERE role = 'manager'
		ORDER BY user_id DESC
	`)

	if err != nil {
		fmt.Println("❌ DB error:", err)
		sendMessage(ctx, api, chatID, "❌ ошибка загрузки менеджеров")
		return
	}
	defer rows.Close()

	found := false

	for rows.Next() {

		found = true

		var id int64
		var name, role string

		if err := rows.Scan(&id, &name, &role); err != nil {
			continue
		}

		text := fmt.Sprintf(
			"👨‍💼 <b>%s</b>\n🆔 %d\n🔑 %s",
			name, id, role,
		)

		msg := maxbot.NewMessage().
			SetChat(chatID).
			SetText(text).
			SetFormat("html")

		// =========================
		// ✔ KEYBOARD BUILDER (MAX SDK)
		// =========================
		keyboard := api.Messages.NewKeyboardBuilder()

		// 1 строка
		keyboard.AddRow().
			AddCallback("👤 Профиль", schemes.DEFAULT, fmt.Sprintf("user_profile:%d", id)).
			AddCallback("🔴 Снять", schemes.NEGATIVE, fmt.Sprintf("remove_manager:%d", id))

		// 2 строка
		keyboard.AddRow().
			AddCallback("⬅️ Назад", schemes.DEFAULT, "admin_panel")

		msg.AddKeyboard(keyboard)

		api.Messages.Send(ctx, msg)
	}

	if !found {
		//fmt.Println("✔ менеджеров нет")
		sendMessage(ctx, api, chatID, "❌ менеджеров нет")
	}
}





func normalizeStatus(s string) string {
	switch s {
	case "Новая", "new", "NEW":
		return "new"
	case "В работе", "in work", "working":
		return "in_progress"
	case "Одобрено", "approved":
		return "approved"
	case "Отклонено", "rejected":
		return "rejected"
	case "Отменено", "cancelled":
		return "cancelled"
	default:
		return s
	}
}



func getUserRole(userID int64) string {
	var role string
	err := db.QueryRow("SELECT role FROM users WHERE user_id = ?", userID).Scan(&role)
	if err != nil {
		return "user"
	}
	return role
}

func contains(arr []string, v string) bool {
	for _, a := range arr {
		if a == v {
			return true
		}
	}
	return false
}



func updateRequestStatus(chatID int64, ctx context.Context, api *maxbot.Api, reqID, status string, msgText string) {

	var exists int
	err := db.QueryRow(`
		SELECT COUNT(1)
		FROM requests
		WHERE id = ?
	`, reqID).Scan(&exists)

	if err != nil || exists == 0 {
		sendMessage(ctx, api, chatID, "❌ Заявка не найдена")
		return
	}

	_, err = db.Exec(`
		UPDATE requests
		SET request_status = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, status, reqID)

	if err != nil {
		sendMessage(ctx, api, chatID, "❌ ошибка обновления")
		return
	}

	sendMessage(ctx, api, chatID, msgText)
}





func sendLawSelect(ctx context.Context, api *maxbot.Api, chatID int64) {

	kb := api.Messages.NewKeyboardBuilder()

	kb.AddRow().
		AddCallback("📜 44-ФЗ", schemes.DEFAULT, "law_44").
		AddCallback("📜 223-ФЗ", schemes.DEFAULT, "law_223")

	kb.AddRow().
		AddCallback("🏗 ПП РФ 615", schemes.DEFAULT, "law_615")
		
	kb.AddRow().
		AddCallback("⬅️ Назад", schemes.DEFAULT, "main_menu")

	msg := maxbot.NewMessage().
		SetChat(chatID).
		SetText("📚 Выберите закон:").
		AddKeyboard(kb)

	api.Messages.Send(ctx, msg)
}





func sendEditMenu(ctx context.Context, api *maxbot.Api, chatID int64) {

	state := users[chatID]

	if state == nil || state.ChatID != chatID {
		sendMessage(ctx, api, chatID, "❌ Нельзя редактировать чужой профиль")
		return
	}

	kb := &maxbot.Keyboard{}

	kb.AddRow().
		AddCallback("👤 Имя", schemes.DEFAULT, "edit_name").
		AddCallback("⚧ Пол", schemes.DEFAULT, "edit_gender")

	kb.AddRow().
		AddCallback("🏢 Организация", schemes.DEFAULT, "edit_org").
		AddCallback("🧾 ИНН", schemes.DEFAULT, "edit_inn")

	kb.AddRow().
		AddCallback("📞 Телефон", schemes.DEFAULT, "edit_phone")
		
	kb.AddRow().
		AddCallback("📸 Фото", schemes.DEFAULT, "edit_photo")

	kb.AddRow().
		AddCallback("👍 Готово", schemes.DEFAULT, "edit_done")

	sendMessageWithKeyboard(ctx, api, chatID, "✏️ Что редактировать?", kb)
}



func handleMessage(
    ctx context.Context,
    api *maxbot.Api,
    chatID int64,
    text string,
    msg schemes.Message,
) {

text = strings.TrimSpace(text)

attachments := msg.Body.Attachments
	
	// =========================
    // INIT STATE
    // =========================
    state := users[chatID]
    if state == nil {
        state = &UserState{ChatID: chatID}
        users[chatID] = state
    }

    text = strings.TrimSpace(text)

    // =========================
    // SAFETY
    // =========================
    defer func() {
        if r := recover(); r != nil {
            fmt.Println("💥 PANIC CAUGHT:", r)
        }
        users[chatID] = state
    }()

    // =========================
    // DEBUG INPUT
    // =========================
    //fmt.Println("📩 MESSAGE:", text)
    //fmt.Println("📍 STATE STEP:", state.Step)

    // =========================
    // EDIT MODE
    // =========================
	if state.EditField != "" &&
	state.Step != "fill_value" &&
	state.Step != "edit_payment" {

		field := state.EditField
		state.EditField = ""

		switch field {

		case "name":
			_, err := db.Exec(`UPDATE users SET name=? WHERE user_id=?`, text, chatID)
			if err != nil {
				sendMessage(ctx, api, chatID, "❌ ошибка сохранения")
				return
			}

		case "org":
			_, err := db.Exec(`UPDATE users SET organization=? WHERE user_id=?`, text, chatID)
			if err != nil {
				sendMessage(ctx, api, chatID, "❌ ошибка сохранения")
				return
			}

		case "inn":
			_, err := db.Exec(`UPDATE users SET inn=? WHERE user_id=?`, text, chatID)
			if err != nil {
				sendMessage(ctx, api, chatID, "❌ ошибка сохранения")
				return
			}

		case "phone":
			_, err := db.Exec(`UPDATE users SET phone=? WHERE user_id=?`, text, chatID)
			if err != nil {
				sendMessage(ctx, api, chatID, "❌ ошибка сохранения")
				return
			}

		case "gender":
			_, err := db.Exec(`UPDATE users SET gender=? WHERE user_id=?`, text, chatID)
			if err != nil {
				sendMessage(ctx, api, chatID, "❌ ошибка сохранения")
				return
			}
		}

		sendMessage(ctx, api, chatID, "✅ Сохранено")

		profile, _ := loadUser(db, chatID)
		sendProfile(ctx, api, chatID, profile)

		return
	}




	if state.Step == "waiting_photo" {

		if len(attachments) == 0 {
			sendMessage(ctx, api, chatID, "📸 Отправьте фото")
			return
		}

		for _, a := range attachments {

			photo, ok := a.(*schemes.PhotoAttachment)
			if !ok {
				continue
			}

			token := photo.Payload.Token

			state.Photo = &schemes.PhotoTokens{
				Photos: map[string]schemes.PhotoToken{
					"0": {
						Token: token,
					},
				},
			}

			_, err := db.Exec(`
				UPDATE users
				SET photo_url=?
				WHERE user_id=?
			`, token, chatID)

			if err != nil {
				fmt.Println("PHOTO SAVE ERROR:", err)
				sendMessage(ctx, api, chatID, "❌ ошибка сохранения")
				return
			}

			state.PhotoURL = token
			state.Step = ""

			sendMessage(ctx, api, chatID, "✅ Фото обновлено")

			sendProfile(ctx, api, chatID, state)

			return
		}
	}
	
	
	
	
	
	if state.Step == "fill_value" {

		reqID := state.EditRequestID
		field := state.EditField
		value := text

		//fmt.Println("🔥 EDIT FIELD:", field)

		var column string

		switch field {
		case "title":
			column = "title"

		case "price":
			column = "price"

		case "guarantee_sum":
			column = "guarantee_sum"

		case "address":
			column = "customer_address"

		case "deadline":
			column = "deadline"

		case "customer":
			column = "customer"
			
			
		case "agent_reward":

			
			// =========================
			// 🔥 ИЩЕМ ЧИСЛО В ТЕКСТЕ
			// =========================
			re := regexp.MustCompile(`\d[\d\s.,]*`)
			match := re.FindString(text)

			//fmt.Println("💰 MATCH:", match)

			if match == "" {
				sendMessage(ctx, api, chatID, "❌ не найдена сумма")
				return
			}

			// =========================
			// чистим число
			// =========================
			match = strings.ReplaceAll(match, " ", "")
			match = strings.ReplaceAll(match, ",", ".")

			amount, err := strconv.ParseFloat(match, 64)
			if err != nil {
				//fmt.Println("❌ PARSE ERROR:", err, "VALUE:", match)
				sendMessage(ctx, api, chatID, "❌ неверная сумма")
				return
			}

			//fmt.Println("💰 PARSED:", amount)

			reqID := state.EditRequestID
			month := time.Now().Format("2006-01")

			// =========================
			// 1. Обновляем заявку
			// =========================
			_, err = db.Exec(`
				UPDATE requests
				SET agent_reward = ?,
					request_status = 'approved',
					updated_at = CURRENT_TIMESTAMP
				WHERE id = ?
			`, amount, reqID)

			if err != nil {
				fmt.Println("❌ DB ERROR requests:", err)
				sendMessage(ctx, api, chatID, "❌ ошибка сохранения заявки")
				return
			}

			// =========================
			// 2. создаём запись finance если нет
			// =========================
			_, err = db.Exec(`
				INSERT OR IGNORE INTO manager_finance (manager_id, month)
				VALUES (?, ?)
			`, chatID, month)

			if err != nil {
				fmt.Println("❌ INSERT finance error:", err)
			}

			// =========================
			// 3. обновляем статистику
			// =========================
			_, err = db.Exec(`
				UPDATE manager_finance
				SET approved_requests = approved_requests + 1,
					total_requests = total_requests + 1,
					total_profit = total_profit + ?,
					updated_at = CURRENT_TIMESTAMP
				WHERE manager_id = ?
				AND month = ?
			`, amount, chatID, month)

			if err != nil {
				fmt.Println("❌ UPDATE finance error:", err)
			}

			// =========================
			// 4. ЧИТАЕМ АКТУАЛЬНЫЕ ДАННЫЕ
			// =========================
			var totalProfit float64
			var percent float64

			err = db.QueryRow(`
				SELECT total_profit, manager_percent
				FROM manager_finance
				WHERE manager_id = ?
				AND month = ?
			`, chatID, month).Scan(&totalProfit, &percent)

			if err != nil {
				fmt.Println("❌ SELECT finance error:", err)
			}

			// =========================
			// 5. считаем зарплату
			// =========================
			salary := totalProfit * percent / 100.0

			// =========================
			// 6. сохраняем зарплату
			// =========================
			_, err = db.Exec(`
				UPDATE manager_finance
				SET manager_salary = ?
				WHERE manager_id = ?
				AND month = ?
			`, salary, chatID, month)

			if err != nil {
				fmt.Println("❌ salary update error:", err)
			}

			// =========================
			// очистка state
			// =========================
			state.Step = ""
			state.EditField = ""
			state.EditRequestID = 0

			sendMessage(ctx, api, chatID, "✅ Заявка одобрена")
			sendMainMenu(ctx, api, chatID)

			return			
					
			
			
		
			

		default:
			sendMessage(ctx, api, chatID, "❌ неизвестное поле: "+field)
			return
		}

		query := fmt.Sprintf("UPDATE requests SET %s=? WHERE id=?", column)

		_, err := db.Exec(query, value, reqID)
		if err != nil {
			fmt.Println("❌ UPDATE ERROR:", err, "QUERY:", query)
			sendMessage(ctx, api, chatID, "❌ ошибка сохранения")
			return
		}

		sendMessage(ctx, api, chatID, "✅ Сохранено")

		// сброс состояния
		state.Step = ""
		state.EditField = ""

		// 🔥 заново грузим заявку
		req, err := loadRequest(db, reqID)
		if err != nil {
			sendMessage(ctx, api, chatID, "❌ ошибка загрузки")
			return
		}

		msg := maxbot.NewMessage().
			SetChat(chatID).
			SetFormat("html").
			SetText(buildRequestFillText(req, true)) // ✅ ВАЖНО

		msg.AddKeyboard(buildFillRequestKeyboard(api, reqID))

		api.Messages.Send(ctx, msg)

		return
	}
	


	
	
    // =========================
    // FSM
    // =========================
    switch state.Step {

    
	

case "edit_payment":

	var query string

	switch state.EditField {

	case "bank_name":

		query = `
			UPDATE users
			SET bank_name = ?,
				updated_at = CURRENT_TIMESTAMP
			WHERE user_id = ?
		`

	case "card_number":

		query = `
			UPDATE users
			SET card_number = ?,
				updated_at = CURRENT_TIMESTAMP
			WHERE user_id = ?
		`

	case "sbp_phone":

		query = `
			UPDATE users
			SET sbp_phone = ?,
				updated_at = CURRENT_TIMESTAMP
			WHERE user_id = ?
		`
	}

	_, err := db.Exec(query, text, chatID)

	if err != nil {

		fmt.Println("❌ PAYMENT SAVE ERROR:", err)

		sendMessage(ctx, api, chatID, "❌ ошибка сохранения")

		return
	}

	state.Step = ""
	state.EditField = ""

	sendMessage(ctx, api, chatID, "✅ Реквизиты сохранены")

	showManagerPaymentInfo(ctx, api, chatID)

	return


	
	
	
	
	
	
	
	// =========================
    case "waiting_name":
        //fmt.Println("➡️ STEP: waiting_name")

        state.Name = text
        state.Step = "waiting_gender"

        kb := api.Messages.NewKeyboardBuilder()
        kb.AddRow().
            AddCallback("👨 Мужской", schemes.POSITIVE, "gender_male").
            AddCallback("👩 Женский", schemes.POSITIVE, "gender_female")

        msgOut := maxbot.NewMessage().
            SetChat(chatID).
            SetText("👤 Выберите пол:").
            AddKeyboard(kb)

        //fmt.Println("📤 SEND gender keyboard")

        if err := api.Messages.Send(ctx, msgOut); err != nil {
            fmt.Println("❌ SEND ERROR:", err)
        }

        return

    // =========================
    case "waiting_company":
        //fmt.Println("➡️ STEP: waiting_company")

        state.Organization = text
        state.Step = "waiting_inn"

        sendMessage(ctx, api, chatID, "🧾 Введите ИНН:")
        return

    // =========================
    case "waiting_inn":
        //fmt.Println("➡️ STEP: waiting_inn")

        if len(text) < 10 {
            sendMessage(ctx, api, chatID, "❌ ИНН слишком короткий")
            return
        }

        state.INN = text
        state.Step = "waiting_phone"

        sendMessage(ctx, api, chatID, "📞 Введите телефон:")
        return
	
	// =========================

	case "waiting_phone":
		//fmt.Println("➡️ STEP: waiting_phone")
		//fmt.Println("INPUT PHONE:", text)

		digits := ""
		for _, r := range text {
			if r >= '0' && r <= '9' {
				digits += string(r)
			}
		}

		if len(digits) == 11 && digits[0] == '8' {
			digits = "7" + digits[1:]
		}

		if len(digits) == 11 && digits[0] == '7' {
			digits = "+" + digits
		} else {
			sendMessage(ctx, api, chatID, "❌ Введите номер: +7XXXXXXXXXX")
			return
		}

		if len(digits) != 12 {
			sendMessage(ctx, api, chatID, "❌ Неверный номер")
			return
		}

		state.Phone = digits

		// ❌ УБРАЛИ waiting_max
		state.Step = ""

		users[chatID] = state

		//fmt.Println("✅ PHONE SAVED, END FLOW")

		saveUser(db, state)

		sendMessage(ctx, api, chatID,
			"✅ Номер сохранён!\nАнкета завершена",
		)

		sendProfile(ctx, api, chatID, state)

		return



















	case "req_number":

		//fmt.Println("➡️ REQ_NUMBER:", text)

		number := normalizeNumber(text)

		if number == "" {
			sendMessage(ctx, api, chatID, "❌ Введите корректный номер закупки")
			return
		}

		// ✅ сохраняем
		state.RequestNumber = number

		msg := maxbot.NewMessage().
			SetChat(chatID).
			SetFormat("html").
			SetText(fmt.Sprintf(
				"📦 Заявка\n\n"+
					"%s\n"+
					"🔢<b> № %s</b>\n\n",
				formatLaw(state.LawType),
				state.RequestNumber,
			))

		kb := api.Messages.NewKeyboardBuilder()
		kb.AddRow().
			AddCallback("📨 Отправить", schemes.POSITIVE, "request_submit").
			AddCallback("✏️ Изменить номер", schemes.POSITIVE, "edit_number")
				
		kb.AddRow().
			AddCallback("🏠 Меню", schemes.NEGATIVE, "main_menu")

		msg.AddKeyboard(kb)

		api.Messages.Send(ctx, msg)
		return
		
	case "fill_value":


		if state.EditRequestID == 0 || state.EditRequestField == "" {
			sendMessage(ctx, api, chatID, "❌ ошибка состояния")
			return
		}

		query := fmt.Sprintf(
			"UPDATE requests SET %s=?, updated_at=CURRENT_TIMESTAMP WHERE id=?",
			state.EditRequestField,
		)

		_, err := db.Exec(query, text, state.EditRequestID)
		if err != nil {
			fmt.Println("❌ UPDATE ERROR:", err)
			sendMessage(ctx, api, chatID, "❌ ошибка сохранения")
			return
		}

		sendMessage(ctx, api, chatID, "✅ Сохранено")

		// ✅ СБРОС (ВАЖНО)
		state.Step = ""
		state.EditRequestField = ""
		state.EditRequestID = 0

		// 🔁 вернуть заявки
		handleAllRequests(ctx, api, chatID, []string{"in_progress"})
		return	
		




	
	

	// =========================
	// DEFAULT
	// =========================
	fmt.Println("❌ NOT HANDLED:", text)
}}






func safe(s string) string {
	if s == "" {
		return "—"
	}
	return s
}




func normalizeNumber(s string) string {
    // убираем "№"
    s = strings.ReplaceAll(s, "№", "")
    
    // убираем всё кроме цифр
    re := regexp.MustCompile(`\D`)
    s = re.ReplaceAllString(s, "")

    return strings.TrimSpace(s)
}




func getGenderInfo(gender string) (string, string) {
	nameIcon := "👤"
	genderText := "—"

	switch gender {
	case "М", "Мужской":
		nameIcon = "👨"
		genderText = "Мужской"
	case "Ж", "Женский":
		nameIcon = "👩"
		genderText = "Женский"
	}

	return nameIcon, genderText
}

func sendProfile(ctx context.Context, api *maxbot.Api, chatID int64, state *UserState) {

	loadUser(db, state.ChatID)

	nameIcon, genderText := getGenderInfo(state.Gender)

	// =========================
	// 📝 ТЕКСТ ПРОФИЛЯ
	// =========================
	text :=
		nameIcon + " Имя: " + state.Name + "\n" +
			"⚧ Пол: " + genderText + "\n" +
			"🏢 Организация: " + state.Organization + "\n" +
			"🧾 ИНН: " + state.INN + "\n" +
			"📞 Телефон: " + state.Phone + "\n"

	// =========================
	// 🔘 КНОПКИ
	// =========================
	kb := sendProfileMenu(api, state, chatID)

	// =========================
	// 📩 СООБЩЕНИЕ
	// =========================
	msg := maxbot.NewMessage().
		SetChat(chatID).
		SetText(text).
		AddKeyboard(kb)

	// =========================
	// 📸 ФОТО
	// =========================
	if state.Photo != nil {
		msg.AddPhoto(state.Photo)
	}

	// =========================
	// SEND
	// =========================
	err := api.Messages.Send(ctx, msg)
	if err != nil {
		log.Println("❌ Ошибка отправки профиля:", err)
	}
}

//меню анкеты
func sendProfileMenu(api *maxbot.Api, state *UserState, viewerID int64) *maxbot.Keyboard {

	kb := api.Messages.NewKeyboardBuilder()



	// 🔒 показываем редактирование только владельцу
	if viewerID == state.ChatID {
		kb.AddRow().
			AddCallback("✏️ Редактировать", schemes.POSITIVE, "edit_profile")
	}

	kb.AddRow().
		AddCallback("👍 Готово", schemes.NEGATIVE, "back_to_menu")

	return kb
}







func sendMainMenu(ctx context.Context, api *maxbot.Api, chatID int64) {

	state, _ := loadUser(db, chatID)

	kb := main_menu(api, state)

	msg := maxbot.NewMessage().
		SetChat(chatID).
		SetText("🏠 Главное меню").
		AddKeyboard(kb)

	api.Messages.Send(ctx, msg)
}


//главное меню
func main_menu(api *maxbot.Api, state *UserState) *maxbot.Keyboard {

	kb := api.Messages.NewKeyboardBuilder()

	//fmt.Println("Роль:", state.Role)

	nameIcon := "👤"
	if state != nil {
		icon, _ := getGenderInfo(state.Gender)
		nameIcon = icon
	}

	// =========================
	// 👤 ПРОФИЛЬ (ВСЕ)
	// =========================
	kb.AddRow().
		AddCallback(nameIcon+" Профиль", schemes.DEFAULT, "profile")

	// =========================
	// 👤 USER
	// =========================
	if state.Role == "user" {

		active := countUserRequests(state.ChatID, []string{"new"})
		work := countUserRequests(state.ChatID, []string{"in_progress"})
		approved := countUserRequests(state.ChatID, []string{"approved"})
		rejected := countUserRequests(state.ChatID, []string{"rejected"})
		cancelled := countUserRequests(state.ChatID, []string{"cancelled"})

		kb.AddRow().
			AddCallback("📝 Подать заявку", schemes.POSITIVE, "create_request")

		kb.AddRow().
			AddCallback(fmt.Sprintf("🆕 Активные (%d)", active), schemes.POSITIVE, "my_requests_active")

		kb.AddRow().
			AddCallback(fmt.Sprintf("📊 В работе (%d)", work), schemes.DEFAULT, "my_requests_work").
			AddCallback(fmt.Sprintf("✅ Одобренные (%d)", approved), schemes.DEFAULT, "my_requests_approved")

		kb.AddRow().
			AddCallback(fmt.Sprintf("❌ Отклоненные (%d)", rejected), schemes.DEFAULT, "my_requests_rejected").
			AddCallback(fmt.Sprintf("🚫 Отмененные (%d)", cancelled), schemes.DEFAULT, "my_requests_cancelled")
	}

	// =========================
	// 👨‍💼 MANAGER
	// =========================
	if state.Role == "manager" {

		newCount := countNewRequests()
		workCount := countManagerRequests(state.ChatID, []string{"in_progress"})
		approved := countManagerRequests(state.ChatID, []string{"approved"})
		rejected := countManagerRequests(state.ChatID, []string{"rejected"})

		kb.AddRow().
			AddCallback(fmt.Sprintf("📥 Новые (%d)", newCount), schemes.DEFAULT, "new_requests").
			AddCallback(fmt.Sprintf("📊 В работе (%d)", workCount), schemes.DEFAULT, "in_progress")

		kb.AddRow().
			AddCallback(fmt.Sprintf("✅ Одобренные (%d)", approved), schemes.POSITIVE, "approved_requests").
			AddCallback(fmt.Sprintf("❌ Отклоненные (%d)", rejected), schemes.NEGATIVE, "rejected_requests")

		kb.AddRow().
			AddCallback("💰 Заработная плата", schemes.POSITIVE, "finance_salary")

		kb.AddRow().
			AddCallback("💳 Реквизиты для зарплаты", schemes.POSITIVE, "manager_payment_info")
	}

	// =========================
	// 👑 ADMIN (ОТДЕЛЬНО!)
	// =========================
	if state.Role == "admin" {

		newCount := countAllRequests([]string{"new"})
		workCount := countAllRequests([]string{"in_progress"})
		approved := countAllRequests([]string{"approved"})
		rejected := countAllRequests([]string{"rejected"})

		kb.AddRow().
			AddCallback(fmt.Sprintf("📥 Новые (%d)", newCount), schemes.DEFAULT, "new_requests").
			AddCallback(fmt.Sprintf("📊 В работе (%d)", workCount), schemes.DEFAULT, "in_progress")

		kb.AddRow().
			AddCallback(fmt.Sprintf("✅ Одобренные (%d)", approved), schemes.POSITIVE, "approved_requests").
			AddCallback(fmt.Sprintf("❌ Отклоненные (%d)", rejected), schemes.NEGATIVE, "rejected_requests")

		kb.AddRow().
			AddCallback("👑 Админка", schemes.NEGATIVE, "admin_panel")

		kb.AddRow().
			AddCallback("💰 Зарплаты менеджеров", schemes.POSITIVE, "admin_manager_salary")
	}

	return kb
}





func countAllRequests(statuses []string) int {

	query := `
		SELECT COUNT(*)
		FROM requests
		WHERE 1=1
	`

	var args []interface{}

	// =========================
	// STATUS FILTER
	// =========================
	if len(statuses) > 0 {

		placeholders := []string{}

		for _, s := range statuses {
			placeholders = append(placeholders, "?")
			args = append(args, s)
		}

		query += " AND request_status IN (" + strings.Join(placeholders, ",") + ")"
	}

	var count int

	err := db.QueryRow(query, args...).Scan(&count)
	if err != nil {
		fmt.Println("❌ countAllRequests ERROR:", err)
		return 0
	}

	return count
}




func countUserRequests(userID int64, statuses []string) int {

	query := "SELECT COUNT(*) FROM requests WHERE user_id = ?"
	args := []any{userID}

	conditions := []string{}

	// 🆕 Активные
	if contains(statuses, "new") {
		conditions = append(conditions,
			"(request_status = 'new')")
	}

	// 📊 В работе
	if contains(statuses, "in_progress") {
		conditions = append(conditions,
			"(request_status = 'in_progress')")
	}

	// ✅ Одобренные
	if contains(statuses, "approved") {
		conditions = append(conditions,
			"(request_status = 'approved')")
	}

	// ❌ Отклоненные
	if contains(statuses, "rejected") {
		conditions = append(conditions,
			"(request_status = 'rejected')")
	}

	// 🚫 Отмененные
	if contains(statuses, "cancelled") {
		conditions = append(conditions,
			"(request_status = 'cancelled')")
	}

	if len(conditions) > 0 {
		query += " AND (" + strings.Join(conditions, " OR ") + ")"
	}

	//fmt.Println("USER COUNT SQL:", query)
	//fmt.Println("ARGS:", args)

	var count int

	err := db.QueryRow(query, args...).Scan(&count)
	if err != nil {
		fmt.Println("COUNT USER ERROR:", err)
		return 0
	}

	return count
}

func countManagerRequests(managerID int64, statuses []string) int {

	query := `
		SELECT COUNT(*)
		FROM requests
		WHERE manager_id = ?
	`

	args := []any{managerID}

	if len(statuses) > 0 {

		placeholders := make([]string, len(statuses))

		for i, s := range statuses {
			placeholders[i] = "?"
			args = append(args, s)
		}

		query += " AND request_status IN (" +
			strings.Join(placeholders, ",") + ")"
	}

	//fmt.Println("MANAGER COUNT SQL:", query)
	//fmt.Println("ARGS:", args)

	var count int

	err := db.QueryRow(query, args...).Scan(&count)
	if err != nil {
		fmt.Println("COUNT MANAGER ERROR:", err)
		return 0
	}

	return count
}

func countNewRequests() int {

	var count int

	err := db.QueryRow(`
		SELECT COUNT(*)
		FROM requests
		WHERE request_status = 'new'
		AND manager_id IS NULL
	`).Scan(&count)

	if err != nil {
		fmt.Println("COUNT NEW ERROR:", err)
		return 0
	}

	return count
}














//карточка
func buildRequestFillText(r *Request, showHint bool) string {

    text := ""

	if showHint {
		text += "📝 <b>Заполнение заявки</b>\n"
	}
	
	// закон
	if r.Law != "" {
		text += formatLaw(r.Law) + "\n"
	}

	// номер
	if r.Number != "" {
		text += fmt.Sprintf("🔢<b> № %s</b>\n", r.Number)
	}

	// цена
	if r.Price != "" {
		text += fmt.Sprintf("💰<b>%s</b>\n", formatPrice(r.Price))
	}

	// объект
	if r.Title != "" {
		text += fmt.Sprintf("📄 %s\n", r.Title)
	}

	// заказчик
	if r.Customer != "" {
		text += fmt.Sprintf("🏢 %s\n", r.Customer)
	}

	// адрес
	if r.Address != "" {
		text += fmt.Sprintf("📍 %s\n", r.Address)
	}

	// обеспечение
	if r.GuaranteeSum != "" {

		guarantee := strings.TrimSpace(r.GuaranteeSum)

		guarantee = strings.ReplaceAll(
			guarantee,
			"Размер обеспечения исполнения контракта",
			"",
		)

		guarantee = strings.TrimSpace(guarantee)

		text += fmt.Sprintf(
			"💳 <b>Обеспечение контракта</b>\n%s\n",
			guarantee,
		)
	}

	// срок
	if r.Deadline != "" {
		text += fmt.Sprintf("📅 <b>Срок исполнения: %s</b>\n", r.Deadline)
	}

	if showHint {
		text += "\nВыберите, что заполнить:"
	}

	return text
}


//клавиатура заполнения заявки
func buildFillRequestKeyboard(api *maxbot.Api, reqID int) *maxbot.Keyboard {

	kb := api.Messages.NewKeyboardBuilder()

	kb.AddRow().
		AddCallback("📄 Объект закупки", schemes.DEFAULT, fmt.Sprintf("fill_field:%d:title", reqID)).
		AddCallback("🏢 Заказчик", schemes.DEFAULT, fmt.Sprintf("fill_field:%d:customer", reqID))

	kb.AddRow().
		AddCallback("📍 Место нахождения", schemes.DEFAULT, fmt.Sprintf("fill_field:%d:address", reqID))

	kb.AddRow().
		AddCallback("💰 Начальная цена", schemes.DEFAULT, fmt.Sprintf("fill_field:%d:price", reqID))

	kb.AddRow().
		AddCallback("📅 Срок исполнения", schemes.DEFAULT, fmt.Sprintf("fill_field:%d:deadline", reqID))

	kb.AddRow().
		AddCallback("💳 Обеспечение контракта", schemes.DEFAULT, fmt.Sprintf("fill_field:%d:guarantee_sum", reqID))

	kb.AddRow().
		AddCallback("👍 Готово", schemes.POSITIVE, fmt.Sprintf("fill_done:%d", reqID)).
		AddCallback("⬅️ Назад", schemes.NEGATIVE, "my_requests")

	return kb
}










//загрузка из базы
func loadRequest(db *sql.DB, id int) (*Request, error) {

	var r Request

	var title, customer, price, address sql.NullString
	var guarantee sql.NullString
	var deadline sql.NullString

	err := db.QueryRow(`
		SELECT 
			id, 
			user_id,
			manager_id,
			law, 
			number, 
			title, 
			customer, 
			price, 
			customer_address,
			guarantee_sum,
			deadline,
			request_status
		FROM requests
		WHERE id = ?
	`, id).Scan(
		&r.ID,
		&r.UserID,
		&r.ManagerID,
		&r.Law,
		&r.Number,
		&title,
		&customer,
		&price,
		&address,
		&guarantee,
		&deadline,
		&r.Status,
	)

	if err != nil {
		return nil, err
	}

	// безопасный маппинг
	if title.Valid {
		r.Title = title.String
	}

	if customer.Valid {
		r.Customer = customer.String
	}

	if price.Valid {
		r.Price = price.String
	}

	if address.Valid {
		r.Address = address.String
	}

	if guarantee.Valid {
		r.GuaranteeSum = guarantee.String
	}

	if deadline.Valid {
		r.Deadline = deadline.String
	}

	return &r, nil
}

func formatPrice(value string) string {

	clean := ""

	for _, r := range value {

		// цифры
		if r >= '0' && r <= '9' {
			clean += string(r)
		}

		// запятая или точка
		if r == ',' || r == '.' {
			clean += string(r)
		}
	}

	if clean == "" {
		return "—"
	}

	// запятую в точку
	clean = strings.ReplaceAll(clean, ",", ".")

	price, err := strconv.ParseFloat(clean, 64)
	if err != nil {
		return "—"
	}

	s := fmt.Sprintf("%.2f", price)

	parts := strings.Split(s, ".")
	intPart := parts[0]
	fracPart := parts[1]

	n := len(intPart)

	result := ""

	for i, c := range intPart {

		if i > 0 && (n-i)%3 == 0 {
			result += " "
		}

		result += string(c)
	}

	return result + "," + fracPart + " ₽"
}


func formatStatus(s string) string {
	switch s {
	case "new":
		return "🆕 Новая"
	case "in_progress":
		return "🟡 В работе"
	case "approved":
		return "✅ Одобрена"
	case "rejected":
		return "❌ Отклонена"
	case "cancelled":
		return "🚫 Отменена"
	default:
		return s
	}
}

// ================= БАЗА ДАННЫХ =================
func initDB() {
	var err error

	db, err = sql.Open("sqlite3", "bot.db")
	if err != nil {
		log.Fatal("❌ Ошибка открытия БД:", err)
	}

	if err = db.Ping(); err != nil {
		log.Fatal("❌ БД не отвечает:", err)
	}

	// ================= USERS =================
	_, err = db.Exec(`
	CREATE TABLE IF NOT EXISTS users (
		user_id INTEGER PRIMARY KEY,

		name TEXT,
		gender TEXT,
		organization TEXT,
		inn TEXT,
		phone TEXT,
		photo_url TEXT,
		
		bank_name TEXT,
		card_number TEXT,
		sbp_phone TEXT,

		role TEXT DEFAULT 'user',
		is_active INTEGER DEFAULT 1,

		manager_id INTEGER,

		last_activity TIMESTAMP, -- 🔥 ВАЖНО ДЛЯ ОНЛАЙНА

		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)
	`)
	if err != nil {
		log.Fatal("❌ Ошибка создания users:", err)
	}

	// ================= REQUESTS =================
	_, err = db.Exec(`
	CREATE TABLE IF NOT EXISTS requests (
		id INTEGER PRIMARY KEY AUTOINCREMENT,

		user_id INTEGER,

		law TEXT,
		number TEXT,
		title TEXT,
		customer TEXT,
		customer_address TEXT,
		
		price INTEGER DEFAULT 0,

		request_status TEXT DEFAULT 'new',

		manager_id INTEGER,
		comment TEXT,
		
		agent_reward REAL DEFAULT 0,

		profit INTEGER DEFAULT 0,

		action TEXT,
		finance_month TEXT,

		taken_at DATETIME,
		processed_at DATETIME,
		closed_at DATETIME,
		closed_by INTEGER,
		
		guarantee_sum TEXT,
	    deadline TEXT,
		
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,

		UNIQUE(user_id, number, law)
	)
	`)
	
	if err != nil {
		log.Fatal("❌ Ошибка создания requests:", err)
	}


	_, err = db.Exec(`
	CREATE TABLE IF NOT EXISTS manager_finance (
		id INTEGER PRIMARY KEY AUTOINCREMENT,

		manager_id INTEGER,
		month TEXT NOT NULL,

		total_requests INTEGER DEFAULT 0,
		approved_requests INTEGER DEFAULT 0,
		rejected_requests INTEGER DEFAULT 0,

		total_profit REAL DEFAULT 0,
		manager_percent REAL DEFAULT 10,
		manager_salary REAL DEFAULT 0,

		is_paid INTEGER DEFAULT 0,

		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		
		UNIQUE(manager_id, month)
	)
	`)	
	
	
	if err != nil {
		log.Fatal("❌ Ошибка создания manager_finance:", err)
	}

	_, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_requests_user ON requests(user_id);`)
	if err != nil {
		log.Println("❌ Ошибка индекса user:", err)
	}

	_, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_requests_status ON requests(request_status);`)
	if err != nil {
		log.Println("❌ Ошибка индекса status:", err)
	}

	_, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_requests_number ON requests(number);`)
	if err != nil {
		log.Println("❌ Ошибка индекса number:", err)
	}

	_, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_requests_manager ON requests(manager_id);`)
		if err != nil {
			log.Println("❌ Ошибка индекса manager:", err)
		}
		
	_, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_requests_finance_month ON requests(finance_month);`)
	if err != nil {
		log.Println("❌ Ошибка индекса finance_month:", err)
	}


	fmt.Println("✅ База данных готова")
}


//загрузка анкеты
func loadUser(db *sql.DB, userID int64) (*UserState, error) {

	var u UserState

	var org, inn, phone, photo sql.NullString

	err := db.QueryRow(`
		SELECT 
			user_id,
			name,
			gender,
			organization,
			inn,
			phone,
			role,
			photo_url
		FROM users
		WHERE user_id = ?
	`, userID).Scan(
		&u.ChatID,
		&u.Name,
		&u.Gender,
		&org,
		&inn,
		&phone,
		&u.Role,
		&photo,
	)

	if err != nil {
		fmt.Println("❌ LOAD USER ERROR:", err)
		return nil, err
	}

	// =========================
	// TEXT FIELDS
	// =========================
	if org.Valid {
		u.Organization = org.String
	}
	if inn.Valid {
		u.INN = inn.String
	}
	if phone.Valid {
		u.Phone = phone.String
	}

	// =========================
	// PHOTO
	// =========================
	if photo.Valid && photo.String != "" {

		u.PhotoURL = photo.String

		u.Photo = &schemes.PhotoTokens{
			Photos: map[string]schemes.PhotoToken{
				"0": {
					Token: photo.String,
				},
			},
		}
	}

	//fmt.Println("✅ USER LOADED:", u.ChatID, u.Name)

	return &u, nil
}

//сохранение анкеты
func saveUser(db *sql.DB, user *UserState) error {

	var role string

	err := db.QueryRow(`
		SELECT role FROM users WHERE user_id = ?
	`, user.ChatID).Scan(&role)

	if err != nil || role == "" {
		if user.ChatID == adminID {
			role = "admin"
		} else {
			role = "user"
		}
	}

	_, err = db.Exec(`
	INSERT INTO users (
		user_id, name, gender, organization, inn, phone, role
	)
	VALUES (?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(user_id) DO UPDATE SET
		name=excluded.name,
		gender=excluded.gender,
		organization=excluded.organization,
		inn=excluded.inn,
		phone=excluded.phone,
		
		role=excluded.role
	`,
		user.ChatID,
		user.Name,
		user.Gender,
		user.Organization,
		user.INN,
		user.Phone,
		role,
	)

	if err != nil {
		log.Println("❌ saveUser DB error:", err)
		return err
	}

	//fmt.Println("✅ USER SAVED:", user.ChatID)

	return nil
}



//сохранить заявку
func saveRequest(ctx context.Context, api *maxbot.Api, chatID int64, state *UserState) {

	res, err := db.Exec(`
	INSERT OR IGNORE INTO requests (
		user_id, law, number
	) VALUES (?, ?, ?)
	`,
		chatID,
		state.LawType,
		state.RequestNumber,
		"new",
	)

	if err != nil {
		fmt.Println("SAVE REQUEST ERROR:", err)
		return
	}

	rows, _ := res.RowsAffected()

		if rows == 0 {

			sendMessage(ctx, api, chatID,
				"⚠️ Эта заявка уже у нас в работе\n📞 С вами скоро свяжется менеджер")

		} else {

			sendMessage(ctx, api, chatID,
				"✅ Заявка отправлена\n📞 С вами скоро свяжется менеджер")

			//fmt.Println("✅ request saved")
		}
}




func sendMessageWithKeyboard(ctx context.Context, api *maxbot.Api, chatID int64, text string, kb *maxbot.Keyboard) {

	msg := maxbot.NewMessage().
		SetChat(chatID).
		SetText(text)

	if kb != nil {
		msg.AddKeyboard(kb)
	}

	if err := api.Messages.Send(ctx, msg); err != nil {
		fmt.Println("Ошибка отправки:", err)
	}
}



// ================= ПРИВЕТСТВИЕ =================

func sendWelcome(api *maxbot.Api, ctx context.Context, chatID int64) {
	// ================= ПРОВЕРКА АНКЕТЫ =================
	if hasProfile(chatID) {
		sendMainMenu(ctx, api, chatID)
		return
	}



	msg := maxbot.NewMessage().SetChat(chatID).SetFormat("html").
	
SetText(`🏦 <b>ПОМОЩЬ В ОФОРМЛЕНИИ БАНКОВСКИХ ГАРАНТИЙ</b>

🚀 <b>Добро пожаловать!</b>
━━━━━━━━━━━━━━━━━━━
💼 <b>Что вы можете сделать:</b>
• Подать заявку на банковскую гарантию
• Получить предварительный расчёт
• Получить консультацию специалиста
• Сопровождение сделки
━━━━━━━━━━━━━━━━━━━
<b>Федералбный закон:</b>
• 223-ФЗ
• 44-ФЗ
• 115-ПП
• 185-ФЗ
• 615-ПП
━━━━━━━━━━━━━━━━━━━
<b>Виды гарантий:</b>
• Исполнение контракта
• Гарантийные обязательства
• Участие в тендере
• Возврат аванса
• Платёжная гарантия

━━━━━━━━━━━━━━━━━━━
<b>Как это работает:</b>
1️⃣ Заполняете заявку
2️⃣ Выбираете тип гарантии
3️⃣ Получаете решение

━━━━━━━━━━━━━━━━━━━
🤝 <b>Работаем без посредников</b>
⚡ Быстро • Надёжно • Онлайн

━━━━━━━━━━━━━━━━━━━
🚀 <b>Начните прямо сейчас — 1 минута до заявки</b>`)


	keyboard := api.Messages.NewKeyboardBuilder()
	keyboard.AddRow().
		AddCallback("Создать анкету", schemes.POSITIVE, "start_profile")

	msg.AddKeyboard(keyboard)

	err := api.Messages.Send(ctx, msg)
	if err != nil {
		fmt.Println("SEND ERROR:", err)
	}
	

}

func hasProfile(chatID int64) bool {

	var id int

	err := db.QueryRow(`
		SELECT user_id FROM users WHERE user_id = ? LIMIT 1
	`, chatID).Scan(&id)

	return err == nil
}






//===========админ панель
func showAdmin(ctx context.Context, api *maxbot.Api, chatID int64) {
	ShowAdminPanel(ctx, api, chatID)
}

func ShowAdminPanel(ctx context.Context, api *maxbot.Api, chatID int64) {


	stats := GetStats()
//fmt.Println("ONLINE:", getOnlineCount())
	text := fmt.Sprintf(
		"📊 <b>Админ-панель</b>\n\n"+
			"👥 <b>Пользователи</b>\n"+
			"• Всего: %d\n"+
			"• Мужчин: %d\n"+
			"• Женщин: %d\n\n"+
			"🟢 Онлайн: %d\n"+
			"• Пользователей: %d\n"+
		    "• Менеджеров: %d\n"+
            "• Админов: %d",
		
		stats.UsersTotal,
		stats.Males,
		stats.Females,

		stats.Online,
		stats.usersOnline,
	    stats.managersOnline,
	    stats.adminsOnline,
	)
	
	

	kb := &maxbot.Keyboard{}
	kb.AddRow().
		AddCallback("📋 Пользователи", schemes.DEFAULT, "admin_users").
		AddCallback("📋 Менеджеры", schemes.DEFAULT, "admin_manager")
		
	kb.AddRow().
	    AddCallback("💰 Зарплаты менеджеров", schemes.POSITIVE, "admin_manager_salary")

	kb.AddRow().AddCallback("🔄 Обновить", schemes.DEFAULT, "admin_panel")
	kb.AddRow().AddCallback("⬅ Назад", schemes.DEFAULT, "main_menu")
	
	
		kb.AddRow().
		AddCallback("📋 Админ", schemes.DEFAULT, "admin_admin_test").
		AddCallback("📋 Менеджер", schemes.DEFAULT, "admin_manager_test").
		AddCallback("📋 Юзер", schemes.DEFAULT, "admin_user_test")

	msg := maxbot.NewMessage().
		SetChat(chatID).
		SetText(text).
		SetFormat("html").
		AddKeyboard(kb)

	err := api.Messages.Send(ctx, msg)
	if err != nil {
		//fmt.Println("❌ admin send error:", err)
	}
}


// ================== Обновление активности ==================

// Старт апдейтера last_activity
func startActivityUpdater() {

	for {

		now := time.Now().Unix()

		for userID, last := range lastActivity {

			// 15 минут оффлайн
			if now-last > 900 {
				delete(lastActivity, userID)
			}
		}

		time.Sleep(60 * time.Second)
	}
}

// Обновление last_activity для пользователя
func updateLastActivity(userID int64) {

	_, err := db.Exec(`
		UPDATE users
		SET last_activity = CURRENT_TIMESTAMP
		WHERE user_id = ?
	`, userID)

	if err != nil {
		fmt.Println("LAST_ACTIVITY ERROR:", err)
	}
}

//==================================






//Статистика
func GetStats() Stats {

	var s Stats

	// =========================
	// ВСЕГО
	// =========================
	db.QueryRow(`
		SELECT COUNT(*)
		FROM users
	`).Scan(&s.UsersTotal)

	// =========================
	// МУЖЧИНЫ
	// =========================
	db.QueryRow(`
		SELECT COUNT(*)
		FROM users
		WHERE gender='М'
	`).Scan(&s.Males)

	// =========================
	// ЖЕНЩИНЫ
	// =========================
	db.QueryRow(`
		SELECT COUNT(*)
		FROM users
		WHERE gender='Ж'
	`).Scan(&s.Females)

	// =========================
	// ОБЩИЙ ОНЛАЙН
	// =========================
	db.QueryRow(`
		SELECT COUNT(*)
		FROM users
		WHERE last_activity >= datetime('now', '-5 minutes')
	`).Scan(&s.Online)

	// =========================
	// ОНЛАЙН USERS
	// =========================
	db.QueryRow(`
		SELECT COUNT(*)
		FROM users
		WHERE role='user'
		AND last_activity >= datetime('now', '-5 minutes')
	`).Scan(&s.usersOnline)

	// =========================
	// ОНЛАЙН MANAGERS
	// =========================
	db.QueryRow(`
		SELECT COUNT(*)
		FROM users
		WHERE role='manager'
		AND last_activity >= datetime('now', '-5 minutes')
	`).Scan(&s.managersOnline)
    
	//админ	
	db.QueryRow(`
		SELECT COUNT(*)
		FROM users
		WHERE role='admin'
		AND last_activity >= datetime('now', '-5 minutes')
	`).Scan(&s.adminsOnline)

	return s
}
