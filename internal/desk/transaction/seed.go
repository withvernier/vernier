package transaction

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

func (w Work) note(title, body string) (int64, error) {
	if err := CheckNoSecrets(w.Context, title, body); err != nil {
		return 0, err
	}
	q := dbgen.New(w.Tx)
	id, err := q.SeedInsertLocalSourceVersion(w.Context, dbgen.SeedInsertLocalSourceVersionParams{
		ObjectKey: title,
		Digest:    fmt.Sprintf("%x", sha256.Sum256([]byte(body))),
	})
	if err != nil {
		return 0, err
	}
	return id, q.SeedInsertNote(w.Context, dbgen.SeedInsertNoteParams{
		ID:    id,
		Title: title,
		Body:  body,
	})
}
func (a *Services) Seed(ctx context.Context, tx pgx.Tx) error {
	w := Work{ctx, tx, a}
	doc, err := w.note("Контракт экспорта", "Сводка заказов за месяц. Для CSV использовать UTF-8 и три колонки period, orders, total. В Excel сохранить числа без округления. Проверять оба формата на одном периоде.")
	if err != nil {
		return err
	}
	if err = dbgen.New(tx).SeedInsertDemoArchitectureLinks(ctx, doc); err != nil {
		return err
	}
	if _, err = w.note("ADR 040 · хранение данных", "Учебный пример. Копия в аналитике относится к версии 0.0.2. В версии 0.0.3 изменился вариант 2. Сравнить затронутые требования до пересмотра плана."); err != nil {
		return err
	}
	parent, err := w.create("Экспорт отчетов", "", "", "", true)
	if err != nil {
		return err
	}
	x, err := w.create("Добавить выгрузку в Excel", parent, "", "", false)
	if err != nil {
		return err
	}
	if _, err = w.receive(Command{Sender: "Анна", Title: "Формат отчета", Body: "В Excel нужны отдельные листы по месяцам и итоговая строка. Проверь, что суммы не округляются.", Task: x}); err != nil {
		return err
	}
	if _, err = w.presentPlan(x, []Criteria{{Text: "Разнести данные по месяцам на отдельные листы.", Source: doc}, {Text: "Показать итоговую сумму без округления.", Source: doc}}); err != nil {
		return err
	}
	csv, err := w.create("Подготовить пример CSV", parent, "", "demo", false)
	if err != nil {
		return err
	}
	q, err := w.presentPlan(csv, []Criteria{{Text: "Выгрузить число заказов и сумму за два месяца в UTF-8.", Source: doc}})
	if err != nil {
		return err
	}
	if err = w.decide(q, "approve", "Учебное решение"); err != nil {
		return err
	}
	sha, err := a.Repos["demo"].Head(ctx, "export-csv")
	if err != nil {
		return err
	}
	if _, err = w.presentResult(Command{Task: csv, Part: "R1", SHA: sha, Body: "В ветке export-csv подготовлен файл export.csv.\n\nperiod,orders,total\n2026-10,32,14400\n2026-11,41,18700"}); err != nil {
		return err
	}
	report, err := w.create("Сверить форматы отчета", parent, "", "", false)
	if err != nil {
		return err
	}
	q, err = w.presentPlan(report, []Criteria{{Text: "Описать методику сравнения итогов CSV и Excel.", Source: doc}})
	if err != nil {
		return err
	}
	if err = w.decide(q, "approve", "Учебное решение"); err != nil {
		return err
	}
	_, err = w.receive(Command{Sender: "Максим", Title: "Сравнить редакции ADR 040", Body: "Проверь, какие изменения варианта хранения затрагивают повторную обработку. Нужен краткий вывод по двум редакциям.", Private: true})
	return err
}
