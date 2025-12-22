package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	_ "net/http/pprof"
	"os"
	"strconv"
	"sync"
	"time"

	//"github.com/stepan031204/ToDo/base"

	_ "github.com/mattn/go-sqlite3"
)

type Task struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Done bool   `json:"done"`
}

type Server struct {
	db     *sql.DB
	logger *log.Logger
	mu     sync.Mutex
}

type Logger struct {
	l    *log.Logger
	file *os.File
}

func NewServer(lg *Logger) (*Server, error) {
	db, err := sql.Open("sqlite3", "tasks.db")
	if err != nil {
		return nil, err
	}

	if err := db.Ping(); err != nil {
		return nil, err
	}

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			done INTEGER NOT NULL
		);`)
	if err != nil {
		return nil, err
	}

	return &Server{
		db:     db,
		logger: lg.l,
	}, nil
}

func NewLogger(path string) (*Logger, error) {
	f, err := os.OpenFile(
		path,
		os.O_CREATE|os.O_WRONLY|os.O_APPEND,
		0666,
	)
	if err != nil {
		return nil, err
	}

	l := log.New(
		f,
		"[ToDo]",
		log.Ldate|log.Ltime|log.Lmicroseconds|log.Lshortfile,
	)
	return &Logger{
		l:    l,
		file: f,
	}, nil

}

// func (s *Server) LogPrintf(format string, v ...any) {
// 	s.logger.Printf(format, v...)
// }

// func initLogger() {
// 	f, err := os.OpenFile("todo.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0666)
// 	if err != nil {
// 		log.Fatalf("Не удалось открыть лог-файл: %v", err)
// 	}
// 	log.SetOutput(f)
// 	log.SetPrefix("[ToDo]")
// 	log.SetFlags(log.Ldate | log.Ltime | log.Lshortfile)
// }

func (s *Server) getTasks(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.QueryContext(ctx, "SELECT id, name, done FROM tasks")
	if err != nil {
		http.Error(w, "Ошибка запроса", http.StatusInternalServerError)
		s.logger.Printf("Ошибка запроса: %v", err)
		return
	}
	if err == context.DeadlineExceeded {
		s.logger.Printf("Запрос превысил таймаут")
	}
	defer rows.Close()

	var tasks []Task
	for rows.Next() {
		var t Task
		var done int
		if err := rows.Scan(&t.ID, &t.Name, &done); err != nil {
			http.Error(w, "Ошибка чтения данных", http.StatusInternalServerError)
			s.logger.Printf("Ошибка чтения данных: %v", err)
			return
		}
		if err == context.DeadlineExceeded {
			s.logger.Printf("Запрос превысил таймаут")
		}
		t.Done = done != 0
		tasks = append(tasks, t)
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(tasks); err != nil {
		http.Error(w, "Ошибка отправки JSON", http.StatusInternalServerError)
		s.logger.Printf("Ошибка отправки JSON: %v", err)
		return
	}

}

func (s *Server) addTask(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()

	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" {
		http.Error(w, "Неверный ввод", http.StatusBadRequest)
		s.logger.Printf("Невернный ввод пользователя: %v", err)
		return
	}
	_, err := s.db.ExecContext(ctx, "INSERT INTO tasks(name, done) VALUES(?, ?)", req.Name, 0)
	if err != nil {
		http.Error(w, "Ошибка вставки", http.StatusInternalServerError)
		s.logger.Printf("Ошибка вставки в базу данных: %v", err)
		return
	}
	if err == context.DeadlineExceeded {
		s.logger.Printf("Запрос превысил таймаут")
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) toggleTask(w http.ResponseWriter, r *http.Request) {

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()

	var req struct {
		ID int `json:"id"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Неверный ввод", http.StatusBadRequest)
		s.logger.Printf("Невернный ввод пользователя: %v", err)
		return
	}

	tx, err := s.db.Begin()
	if err != nil {
		http.Error(w, "Ошибка транзакции", http.StatusInternalServerError)
		s.logger.Printf("Ошибка транзакции: %v", err)
		return
	}
	defer tx.Rollback()

	var done int
	err = tx.QueryRowContext(ctx, "SELECT done FROM tasks WHERE id = ?", req.ID).Scan(&done)
	if err != nil {
		tx.Rollback()
		http.Error(w, "Задача не найдена", http.StatusNotFound)
		s.logger.Printf("Задача не найдена: %v", err)
		return
	}
	if err == context.DeadlineExceeded {
		s.logger.Printf("Запрос превысил таймаут")
	}

	_, err = tx.ExecContext(ctx, "UPDATE tasks SET done = ? WHERE id = ?", 1-done, req.ID)
	if err != nil {
		tx.Rollback()
		http.Error(w, "Ошибка обновления", http.StatusInternalServerError)
		s.logger.Printf("Ошибка обновления базы данных: %v", err)
		return
	}
	if err == context.DeadlineExceeded {
		s.logger.Printf("Запрос превысил таймаут")
	}

	if err := tx.Commit(); err != nil {
		http.Error(w, "Ошибка транзации", http.StatusInternalServerError)
		s.logger.Printf("Ошибка транзации: %v", err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) deleteTask(w http.ResponseWriter, r *http.Request) {

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()

	idStr := r.URL.Query().Get("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Неверный ID", http.StatusBadRequest)
		s.logger.Printf("Неверый ID: %v", err)
		return
	}

	_, err = s.db.ExecContext(ctx, "DELETE FROM tasks WHERE id = ?", id)
	if err != nil {
		http.Error(w, "Ошибка удаления", http.StatusInternalServerError)
		s.logger.Printf("Задача не удалена: %v", err)
		return
	}
	if err == context.DeadlineExceeded {
		s.logger.Printf("Запрос превысил таймаут")
	}
	w.WriteHeader(http.StatusOK)
}

func main() {

	logger, err := NewLogger("todo.log")
	if err != nil {
		log.Fatalf("Ошибка инициализации логера: %v", err)
	}
	defer logger.file.Close()

	srv, err := NewServer(logger)
	if err != nil {
		logger.l.Fatalf("Ошибка инициализации сервера: %v", err)
	}
	defer srv.db.Close()

	http.HandleFunc("/api/tasks", srv.getTasks)
	http.HandleFunc("/api/add", srv.addTask)
	http.HandleFunc("/api/toggle", srv.toggleTask)
	http.HandleFunc("/api/delete", srv.deleteTask)
	http.Handle("/", http.FileServer(http.Dir("./frontend")))

	fmt.Println("🚀 Сервер запущен на http://localhost:8081")
	if err := http.ListenAndServe(":8081", nil); err != nil {
		srv.logger.Fatalf("Http server error: %v", err)
	}

}
