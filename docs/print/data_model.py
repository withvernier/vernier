"""Build the A4 data guide in Quiet Luxury style with Python 3 and ReportLab."""
from pathlib import Path
import re
import os
import sys
from reportlab.lib.colors import HexColor
from reportlab.lib.pagesizes import A4
from reportlab.pdfbase import pdfmetrics as fm
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.pdfgen.canvas import Canvas

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import palette as P  # noqa: E402

root = Path(__file__).resolve().parents[2]
source = (root / "docs/data-model.md").read_text(encoding="utf-8")
links = re.findall(r"\]\((https://[^)]+)\)", source)
assert len(links) == 21, "Review the source links before printing"
P.register_reportlab_fonts(fm, TTFont)
HEAD_SHA, _, HEAD_HUMAN = P.git_head_meta(root)

width, height = A4
m, w = 46, width - 92
ink, body, soft = P.INK, P.BODY, P.MUTED
teal, mint, cloud, hair = P.INK, P.SUBTLE, P.CANVAS, P.RULE
link_hue = P.LINK
rust, sand = P.DANGER, P.DANGER_BG
os.environ.setdefault("SOURCE_DATE_EPOCH", "1797292800")
pdf = Canvas(str(root / "output/pdf/vernier-data-model.pdf"), pagesize=A4, invariant=True)
pdf.setTitle("Vernier. Модель данных, Claims и RealityGraph")
pdf.setAuthor("Vernier")
pdf.setCreator("Vernier")
pdf.setSubject("Версии критериев, приемка работы, подтверждение Git и граф реальности")
pdf.showOutline()
last = 17
page = 0


def line(x1, y1, x2, y2, hue=hair, thick=1):
    pdf.setStrokeColor(HexColor(hue))
    pdf.setLineWidth(thick)
    pdf.line(x1, height-y1, x2, height-y2)


def box(x, y, b, h, color=mint, r=8):
    pdf.setFillColor(HexColor(color))
    pdf.setStrokeColor(HexColor(hair))
    pdf.setLineWidth(0.6)
    pdf.roundRect(x, height-y-h, b, h, r, stroke=1, fill=1)


def text(x, y, s, size=14, font="R", hue=ink, align="left"):
    pdf.setFont(font, size)
    pdf.setFillColor(HexColor(hue))
    measure = fm.stringWidth(s, font, size)
    if align == "center":
        x -= measure/2
    if align == "right":
        x -= measure
    assert x+measure <= width - m + 1 and x >= m - 1, (page, x, s)
    pdf.drawString(x, height-y-size*.83, s)
    return measure


def wrap(s, b=w, size=14, face="R"):
    rows = []
    for line_text in s.splitlines():
        current = ""
        for word in line_text.split():
            test = (current+" "+word).strip()
            if fm.stringWidth(test, face, size) > b:
                rows.append(current)
                current = word
            else:
                current = test
        rows.append(current)
    return rows


def paragraph(y, s, x=m, b=w, size=14, leading=20, face="R", hue=body):
    for row in wrap(s, b, size, face):
        text(x, y, row, size, face, hue)
        y += leading
    return y


def page_start(section, title, lead):
    global page
    page += 1
    pdf.setFillColor(HexColor(P.CANVAS))
    pdf.rect(0, 0, width, height, stroke=0, fill=1)
    pdf.setFillColor(HexColor(P.PAPER))
    pdf.setStrokeColor(HexColor(P.RULE))
    pdf.setLineWidth(0.75)
    pdf.roundRect(22, 18, width - 44, height - 36, 12, stroke=1, fill=1)
    pdf.bookmarkPage(f"p{page}")
    pdf.addOutlineEntry(title, f"p{page}", 0)
    pdf.setFillColor(HexColor(P.OBSIDIAN))
    pdf.roundRect(m, height - 34 - 9, 9, 9, 2, stroke=0, fill=1)
    text(m + 14, 33, "Vernier", 11.5, "B", ink)
    text(m + 72, 34, f"v0.7.0 · {HEAD_SHA}", 9.5, "R", soft)
    text(m + w, 34, section.upper(), 10, "B", soft, "right")
    line(m, 54, m + w, 54, P.RULE_STRONG, 1.0)
    y = paragraph(74, title, size=26, leading=31, face="B", hue=ink)
    return paragraph(y + 10, lead, size=14.5, leading=20) + 16


def end(y):
    print(page, "end", round(y))
    assert y <= 773, (page, y)
    line(m, 784, m+w, 784)
    footer = f"{HEAD_HUMAN} · {HEAD_SHA}" if page == 1 else "К началу"
    label = text(m, 797, footer, 11, "B" if page > 1 else "R", link_hue if page > 1 else soft)
    if page > 1:
        pdf.linkRect("", "p1", (m, height-815, m+label, height-793), relative=0, thickness=0)
    text(m+w, 797, f"{page}  /  {last}", 11, "B", soft, "right")
    pdf.showPage()


def h(y, title):
    text(m, y, title, 17, "B", ink)
    return y+28


def note(y, title, detail, caution=False):
    band, key = (sand, rust) if caution else (mint, teal)
    num = len(wrap(detail, w-34, 13.5))
    box(m, y, w, num*19+52, band)
    text(m+17, y+13, title, 14, "B", key)
    return paragraph(y+37, detail, x=m+17, b=w-34, size=13.5, leading=19) + 15


def item(y, tag, title, detail, shade=teal):
    box(m, y, 42, 28, mint if shade == teal else sand, 5)
    text(m+21, y+8, tag, 12.5, "B", shade, "center")
    text(m+56, y+4, title, 14.5, "B", ink)
    return paragraph(y+27, detail, m+56, w-56, 13.5, 19) + 18


def pair(y, key, value, margin=158, size=13.5):
    line(m, y, m+w, y)
    a = paragraph(y+11, key, b=margin-8, size=size, leading=18, face="B", hue=teal)
    b = paragraph(y+11, value, m+margin, w-margin, size, 18)
    return max(a, b)+10


def arrow(x, y, length):
    line(x, y, x+length, y, teal, 1.5)
    line(x+length-5, y-4, x+length, y, teal, 1.5)
    line(x+length-5, y+4, x+length, y, teal, 1.5)


def chain(y, nodes):
    gap = 31
    b = (w-(len(nodes)-1)*gap)/len(nodes)
    for i, (name, detail) in enumerate(nodes):
        x = m+i*(b+gap)
        if i:
            arrow(x-gap+5, y+34, gap-10)
        box(x, y, b, 68, mint if i == len(nodes)-1 else cloud)
        text(x+b/2, y+14, name, 13.5, "B", teal, "center")
        text(x+b/2, y+37, detail, 13, "R", body, "center")
    return y+68


def toc(y, num, name):
    line(m, y, m+w, y)
    text(m, y+8, name, 13, "B", teal)
    text(m+w, y+8, str(num), 13, "B", teal, "right")
    pdf.linkRect("", f"p{num}", (m, height-y-30, m+w, height-y), relative=0, thickness=0)
    return y+30


y = page_start("Учебный режим", "Как попробовать Vernier",
               "В VRN-102 измените контракт XML ORDER_RESPONSE. Сохранится ли приёмка сборщика чанков?")
y = h(y, "Запуск учебного режима")
y = paragraph(y, "Запустите из каталога vernier. Оставьте терминал открытым.", size=13.5, leading=19)
box(m, y+5, w, 42, cloud)
text(m+16, y+19, "./start.command --demo", 14.5, "B", teal)
y += 63
for title, suffix, detail in [
    ("Учебная почта", "", "Здесь можно ответить на письмо в один клик."),
    ("Учебный редактор", "?editor", "Здесь можно создать план и результат."),
]:
    url = "http://127.0.0.1:8792/" + suffix
    text(m, y, title, 14, "B")
    label = text(m+191, y, url, 13.5, "B", link_hue)
    line(m+191, y+15, m+191+label, y+15, link_hue, .6)
    pdf.linkURL(url, (m, height-y-20, m+w, height-y+4), relative=0, thickness=0)
    y = paragraph(y+21, detail, size=13.5, leading=19) + 10
y = paragraph(y+3, "Рабочая почта на порту 8791 открывается без учебных данных.", size=13.5, leading=19, hue=soft)
y = h(y+18, "Как читать руководство")
for number, title in [
    (2, "Проверить изменение плана на примере Kafka/XML"),
    (3, "Разобраться в истории решений"),
    (4, "Узнать, почему задача с кодом ждет слияния"),
    (5, "Связать задачи, сообщения и материалы"),
    (8, "Посмотреть устройство PostgreSQL и проверки"),
    (11, "Найти ответ, спецификацию и комментарий Jira"),
    (12, "Проверить несколько коммитов на примере адаптера"),
    (14, "Открыть исследования и спецификации"),
    (16, "Сверить таблицы Desk, Claims и поиск PG17"),
    (17, "Проекция RealityGraph и временная модель"),
]:
    y = toc(y, number, title)
end(y)

y = page_start("Сценарий  /  VRN-102", "Изменился только один критерий",
               "На примере Kafka/XML-адаптера (order-gateway) проверим задачу VRN-102 с двумя независимыми частями: R1 (сборщик чанков common) и R2 (контракт ORDER_RESPONSE).")
y = item(y, "1", "Утвердите план 1", "Нажмите «Утвердить план». Для R1 предъявите результат «ChunkReassemblerTest: сборка и дедупликация чанков». Для R2 укажите «ExportXml: единый корень ORDER_RESPONSE». Примите каждую часть отдельно.")
y = item(y, "2", "Измените контракт только в R2", "В VRN-102 выберите «Изменить план». Уточните для R2 новый атрибут профиля в XML ORDER_RESPONSE. Оставьте R1 (модуль common) и его источники без изменений.")
y = item(y, "3", "Утвердите план 2", "Нажмите «На согласование». До утверждения плана 2 прежние решения видны, но подача результатов по задаче приостановлена. Нажмите «Утвердить план».")
y = h(y+5, "Что увидите после утверждения")
for ref, rule, state, a, b in [
    ("R1", "Сборщик чанков (common)", "Приёмка сохранена", teal, mint),
    ("R2", "Контракт XML ORDER_RESPONSE", "Нужен новый результат + A3", rust, sand),
]:
    box(m, y, w, 52, b)
    text(m+16, y+18, ref, 14, "B", a)
    text(m+63, y+18, rule, 14, "R")
    text(m+w-16, y+18, state, 14, "B", a, "right")
    y += 61
y = paragraph(y+6, "Откройте «Историю» и найдите оба плана. Решение по прежней версии R2 осталось в задаче. В «Обзоре» у R2 появится метка «Пересмотреть», у R1 сохранится «Принято».", size=13.5, leading=19)
end(y)

y = page_start("Сценарий  /  Решения", "Как прочитать историю задачи",
               "Каждая просьба принять план или результат получает свой номер. Откройте вкладку «История» в редакторе. В примере ниже номера условные.")
y = chain(y, [("Запрос 12", "R2, версия 1"), ("Возврат", "Есть замечание"), ("Запрос 13", "R2, версия 2")])
y = h(y+28, "Четыре запроса по одной задаче")
for key, value in [
    ("Запрос 10", "Вы утвердили план. Теперь можно предъявить результат каждой части."),
    ("Запрос 11", "Вы приняли R1. Сборщик чанков в common проходит ChunkReassemblerTest."),
    ("Запрос 12", "Вы вернули R2. В ответе ORDER_RESPONSE пропущен обязательный атрибут профиля. Причина остаётся в задаче."),
    ("Запрос 13", "Исполнитель исправил ExportXml и предъявил R2 снова. Новая версия ждёт вашего решения."),
]:
    y = pair(y, key, value, 115)
y = note(y+17, "Что будет, если ответить из старой вкладки",
         "Клиент проверит версию данных и отклонит устаревший ответ. Обновите карточку и сверьте номер запроса. Решение по запросу 12 нельзя перенести на запрос 13, даже при совпадении текста.")
end(y)

y = page_start("Сценарий  /  VRN-103", "Код принят. Почему задача открыта?",
               "Откройте VRN-103 «Сборщик чанков Kafka». Коммит находится в ветке feat/chunk-reassembler. В основной ветке main этого коммита ещё нет.")
y = item(y, "1", "Человек принимает результат", "Проверьте содержимое файла и точный идентификатор коммита (SHA). После приемки в карточке появится «Ждет слияния».")
y = item(y, "2", "Разработчик сливает ветку", "Выполните показанные в карточке команды только для учебного репозитория. В рабочей Почте разработчик может подтвердить локальный fast-forward.")
y = item(y, "3", "Клиент проверяет Git", "Клиент проверит, входит ли принятый коммит в историю локальной ветки main. При успехе сохранит SHA вершины ветки на момент проверки.")
y = chain(y+3, [("Код принят", "Есть решение"), ("SHA в main", "Есть проверка"), ("Завершено", "Видно в задаче")])
y = note(y+22, "Если Git не находит точный SHA",
         "После объединения коммитов (squash) или переноса на другую основу (rebase) у результата может появиться новый SHA. Совпадения названия ветки или сообщения коммита недостаточно. Потребуется сверить результат и предъявить актуальную версию.", True)
end(y)

y = page_start("Связи  /  Задачи", "Когда завершится вся группа",
               "В Потоке выберите группу VRN-101 «Kafka / XML-адаптер». Она объединяет три самостоятельные работы. У каждой свой план и свой результат.")
box(m, y, w, 51, mint)
text(m+16, y+17, "VRN-101", 14, "B", teal)
text(m+112, y+17, "Kafka / XML-адаптер", 15, "B")
y += 51
for idx, (tag, name, sub) in enumerate([
    ("VRN-102", "ORDER_RESPONSE XML", "Проверить схему ответа и совместимость профилей (A3)."),
    ("VRN-103", "Сборщик чанков", "Принять модуль common и подтвердить коммит в main."),
    ("VRN-104", "Интеграция Kafka", "Описать и проверить сквозной прогон в Docker."),
]):
    line(m+19, y, m+19, y+(39 if idx == 2 else 71), teal, 1.4)
    line(m+19, y+39, m+40, y+39, teal, 1.4)
    box(m+40, y+9, w-40, 61, cloud)
    text(m+56, y+20, tag, 13.5, "B", teal)
    text(m+145, y+20, name, 13.5, "B")
    text(m+56, y+41, sub, 13.5, "R", body)
    y += 71
y = h(y+28, "Группа собирает итоги дочерних задач")
y = paragraph(y, "В группу можно вложить другую группу. В интерфейсе группа завершена, когда у нее есть дети и каждый из них завершен. Если нужен собственный результат, выделите его отдельной задачей.")
y = note(y+22, "Что еще потребуется для совместной проверки",
         "В VRN-104 просят описать методику. Чтобы еще и сверить два отчета, выделите отдельную задачу и закрепите обе версии файлов. При замене одного из них повторите сверку.")
end(y)

y = page_start("Связи  /  Переписка", "Кто видит письмо в задаче",
               "Представьте, что коллега в личном письме попросил перенести срок. С задачей работает вся команда. Как сохранить причину решения в тайне?")
y = note(y, "Сейчас клиент рассчитан на одного пользователя",
         "Локальная база хранит текст письма. Значок замка отмечает личное письмо. Проверяйте сценарий на учебных данных, пока нет разделения доступа между пользователями.", True)
y = h(y+24, "Что можно попробовать сейчас")
y = paragraph(y, "В редакторе добавьте сообщение с номером VRN-102. Клиент найдет задачу и свяжет с ней сообщение. Если указать два разных номера или не указывать номер, появится предложение. Его можно принять, связать с задачей или оставить для сведения.")
y = h(y+24, "Как проверены права в эксперименте SQL")
for key, detail in [
    ("Владелец", "Видит связь, если может читать и задачу, и письмо."),
    ("Коллега", "Видит задачу. Без права на письмо даже ссылка на него скрыта."),
    ("Доступ отозван", "При следующем чтении ссылка исчезает из выдачи."),
]:
    y = pair(y, key, detail, 145)
y = paragraph(y+16, "Клиент не пересылает личные письма команде. Если к результату приложен комментарий Jira, перед публикацией отдельно проверьте его текст и адресата (стр. 11).", size=13.5, leading=19)
end(y)

y = page_start("Связи  /  Знания", "Какая версия документа действует",
               "Откройте контракт «Схема ORDER_RESPONSE» по ссылке из R2 задачи VRN-102. В карточке видны редакция, контрольная сумма и связанные задачи.")
y = h(y, "Проверка с двумя редакциями")
y = item(y, "1", "Добавьте материал с тем же названием", "Измените текст. В разделе «Знания» появится версия 2. Ссылка из прежнего плана продолжит открывать версию 1.")
y = item(y, "2", "Выберите новую версию в плане", "Если изменения относятся к R2, выберите версию 2 только для него и утвердите план. Новая ссылка меняет основание критерия даже при том же тексте R2.")
y = h(y+6, "Как читать связи C4")
y = chain(y, [("Система", "Шлюз заказов"), ("Сервис", "REST / Kafka"), ("Компонент", "ExportXml / common")])
y = paragraph(y+14, "Цепочка C4 заканчивается конкретным классом и тестом OrderExportControllerXmlTest. Чтобы подтвердить поведение, проверьте код и прогон eval.", size=13.5, leading=19)
y = note(y+18, "Поиск подсказывает, что прочитать",
         "Встроенный гибридный RAG PostgreSQL 17 и локальный Okapi BM25 fallback работают автономно через нативный macOS Spotlight, POST /api/search/universal и vrn agent search (ADR-0026). Найденный документ сам в план не попадает.")
end(y)

y = page_start("Приложение  /  PostgreSQL", "Как устроено ядро schema.sql (16 таблиц)",
               "Начните с задачи. К ней можно прийти от письма, от версии плана или от запроса на приемку. Ниже таблицы базового ядра schema.sql сгруппированы по вопросам.")
for key, names, desc in [
    ("Что обещано в этой задаче?", "task, plan, plan_part, criterion, part_criterion",
     "У задачи постоянный UUID. План фиксирует набор частей. У каждой части есть ссылки на конкретные версии критериев."),
    ("Откуда взялось требование?", "source_version, architecture_link",
     "Первая запись хранит источник, объект, редакцию и хеш. Вторая указывает, какие узлы связаны и где это описано."),
    ("Кто принял результат?", "review_request, decision",
     "Запрос адресован одному рецензенту. С пустым полем part он касается плана. С заполненным part он касается результата этой части. Возможен один ответ."),
    ("Что проверено и куда попал код?", "check_attempt, check_outcome, git_proof",
     "У каждого запуска свой номер и максимум один исход. Запись о проверке Git содержит номер подачи, репозиторий, ветку, принятый SHA и вершину ветки."),
    ("Кто видит обсуждение?", "message, message_task, message_reader, task_reader",
     "Сообщение и задача соединены отдельной записью. Два списка читателей позволяют проверить оба права доступа."),
]:
    line(m, y, m+w, y)
    text(m, y+11, key, 15, "B", ink)
    text(m, y+34, names, 13.5, "B", teal)
    y = paragraph(y+56, desc, size=13.5, leading=18.5) + 13
end(y)

y = page_start("Приложение  /  PostgreSQL", "Как вычисляется состояние",
               "Восемь представлений SQL показывают принятые обязательства и то, что осталось сделать.")
for left, right in [
    ("current_plan", "Последняя редакция, предъявленная человеку. Может ждать решения."),
    ("approved_plan", "Последний утвержденный план. Служит основой для уже принятых результатов."),
    ("part_basis", "Версии критериев, целевые ветки и обязательные проверки части."),
    ("current_part", "Последняя подача и применимость решения при смене критериев или веток."),
    ("inbox", "Открытые запросы по текущему плану. Поздний ответ по старой версии отклоняется."),
    ("visible_links", "Связи писем и задач, доступные текущей роли PostgreSQL в эксперименте."),
    ("part_progress", "Каких проверок и подтверждений Git пока не хватает по каждой части."),
    ("work_progress", "Общий итог по порядку проверок плана, приемки, тестов и Git."),
]:
    y = pair(y, left, right, 147, 13)
y = note(y+13, "Основные таблицы клиента",
         "desk_meta хранит версии, item задает номер задачи и цель Git. Тексты хранятся в letter, note и submission. В рабочем режиме desk_project связывает базу с репозиторием и веткой.")
end(y)

y = page_start("Приложение  /  Проверка", "Как воспроизвести проверки",
               "Из корня vernier выполните команду от обычного пользователя. Нужен PostgreSQL 17 с доступной командой pg_config.")
box(m, y, w, 51, cloud)
text(m+17, y+17, "go test ./internal/desk/...", 14.5, "B", teal)
y = paragraph(y+68, "Схема: internal/desk/sql/schema/schema.sql. Тесты поднимают временную БД и удаляют ее без доступа к рабочему Hub.")
y = h(y+22, "26 проверок прошли на PostgreSQL 17.11")
for key, detail in [
    ("3", "Повтор предложения, выбор родителя и одинаковое содержимое из разных источников."),
    ("8", "Состав плана, адресат, параллельные запросы и запоздалый ответ."),
    ("4", "Поздний исход теста, неверная ветка и SHA, две цели Git."),
    ("6", "Новый план, выборочный пересмотр и новая подача без прежних подтверждений."),
    ("5", "Повтор сообщения, видимость связи у двух читателей и отзыв доступа."),
]:
    y = pair(y, key, detail, 40)
y = note(y+18, "Что остается за рамками прогона",
         "Тесты идут последовательно. Они не доказывают корректность гонки транзакций, проверки реальных почтовых прав или совместной проверки двух файлов.", True)
end(y)

y = page_start("Приложение  /  Почта", "Что останется в истории задачи",
               "«Повторять ли дубль чанка идемпотентно?» Ответ «Да» хранится в письме. Изменение контракта R2 требует отдельного согласования плана.")
y = h(y, "Где искать записи")
for key, detail in [
    ("question", "По номеру письма можно найти версию плана, от 2 до 8 вариантов, ответ и время. При смене плана открытый вопрос устаревает."),
    ("desk_spec", "Текст спецификации до 32 КиБ связан с запросом на согласование плана."),
    ("desk_pdf", "К запросу прикрепляют до трех PDF по 8 МиБ. Копия с именем и хешем SHA-256 сохранится даже при замене файла на диске."),
    ("jira_comment", "К результату можно приложить черновик с адресом сервера, ключом задачи и текстом комментария."),
]:
    y = pair(y, key, detail, 125)
y = h(y+18, "Когда комментарий попадет в Jira")
y = chain(y, [("draft", "Черновик"), ("unknown", "Исход неизвестен"), ("sent", "Есть номер записи")])
y = paragraph(y+15, "Отправку в подключенную Jira разрешают при приемке. Без разрешения черновик сохранится даже после слияния ветки.", size=13.5, leading=19)
y = note(y+16, "Если ответ Jira потерян",
         "Статус останется unknown. Проверьте задачу в Jira вручную. Чтобы избежать дубликата, клиент не повторит отправку.", True)
end(y)

y = page_start("Приложение  /  Практика", "Как проверить два коммита",
               "В PR #42 проекта order-gateway добавили разбиение крупных ответов Kafka на части. Git показывает два коммита и слияние в develop. Итоги тестов для этих версий здесь неизвестны.")
y = chain(y, [("a11c0de01", "Разбиение ответа"), ("b22c0de02", "Исправления"), ("c33c0de03", "Слияние")])
y = h(y+24, "Что проверить перед приемкой")
y = item(y, "1", "Откройте обе версии в отдельных каталогах", "Для каждого из первых двух коммитов нужен свой git worktree. Успешная проверка второй версии не говорит, собиралась ли первая.")
y = item(y, "2", "Зафиксируйте результаты для каждого SHA", "Полный прогон verifyGateway требует Java 21 и Docker. Укажите команду, полный SHA, число выполненных и пропущенных тестов. Для полного прогона пропуски недопустимы.")
y = h(y+4, "Какие сведения хранит Vernier")
y = paragraph(y, "К результату можно приложить один SHA для репозитория. В текст отчета включите итоги обоих прогонов. После приемки и проверки Git запись git_proof покажет принятый коммит, ветку и ее вершину на момент проверки.", size=13.5, leading=19)
y = note(y+18, "Что еще нельзя подтвердить автоматически",
         "В базе есть check_attempt и check_outcome для попыток и исходов проверок. Клиент пока не создает рабочие каталоги и не запускает verifyGateway. Запись о слиянии подтверждает только попадание кода в ветку.", True)
end(y)

y = page_start("Приложение  /  Границы", "Что готово для проверки",
               "Локальный клиент работает с собственной базой. Решения по плану и результатам сохраняются в ней. Подключать командный Hub для знакомства не нужно.")
y = h(y, "Работает в клиенте (main)")
y = paragraph(y, "Sliding Desk (web/) работает поверх Huma v2 OpenAPI 3.1 и Orval: импорт .eml и карантин внешних сигналов (Claims), утверждение планов OpenSpec с SHA-256, смешанная приёмка частей, изолированный read-only eval по tree_sha, бесконтактное 3-way слияние git merge-tree, встроенный гибридный поиск PG17 и опциональный комментарий Jira.")
y = h(y+20, "Проверено отдельно в PostgreSQL")
y = paragraph(y, "Схема поддерживает несколько репозиториев, обязательные проверки одной подачи и политику доступа на уровне ролей. Для каждой проверки учитывается последняя назначенная попытка; в локальном режиме один оператор.")
y = h(y+20, "Запланировано для командной работы")
y = paragraph(y, "Учетные записи, синхронизация с корпоративными почтовыми ящиками, многопользовательские права доступа, временное охлаждение конфликтов и Collision Radar (ADR-0016).")
y = note(y+20, "Как переходить с архивного CTX",
         "Сначала сопоставить версии и запросы в режиме чтения. При недостатке данных оставить связь неизвестной. Старые решения и письма нельзя отправлять повторно при импорте.")
end(y)


def ref(y, titles, meaning):
    line(m, y, m+w, y)
    x = m
    for i, (index, label) in enumerate(titles):
        if i:
            x += text(x, y+11, "   /   ", 13, "R", soft)
        length = text(x, y+11, label, 13.5, "B", link_hue)
        line(x, y+25, x+length, y+25, link_hue, .5)
        pdf.linkURL(links[index], (x, height-y-29, x+length, height-y-8), relative=0, thickness=0)
        x += length
    return paragraph(y+34, meaning, size=13.5, leading=19) + 13


y = page_start("Источники  /  Статьи", "На какие исследования опирались",
               "Названия ведут к публикациям. Под каждой ссылкой указано, как идея из статьи повлияла на проект Vernier.")
for index, title, detail in [
    (1, "Gotel, Finkelstein, 1994. Requirements traceability",
     "Можно пройти от запроса к требованию и от требования к его реализации. Это две разные части истории."),
    (2, "Buneman, Khanna, Tan, 2001. Why and Where",
     "Хранить отдельно место в документе и основание, по которому его включили в план."),
    (3, "Van der Aalst и соавторы, 2003. Workflow Patterns",
     "Явно указать, какие работы независимы и в какой момент нужны результаты всех ветвей."),
    (4, "Mokhov, Mitchell, Peyton Jones, 2018. Build Systems à la Carte",
     "По аналогии со сборками можно отдельно определять порядок работ и необходимость повторить проверку."),
    (5, "Pang и соавторы, 2019. Zanzibar",
     "После отзыва прав скрывать личные сообщения также из поиска, счетчиков и предварительного просмотра."),
    (6, "Torres-Arias и соавторы, 2019. in-toto",
     "Связывать проверку с конкретной версией артефакта и исполнителем. Подписанные свидетельства в текущем клиенте не проверяются."),
]:
    y = ref(y, [(index, title)], detail)
end(y)

y = page_start("Источники  /  Спецификации", "Какие соглашения пригодятся",
               "Каждая ссылка открывает исходный документ. Здесь перечислены ориентиры для проектирования. Поддержка протоколов целиком не заявлена.")
for titles, meaning in [
    ([(7, "OSLC. Версии"), (8, "Состав версий"), (9, "Требования")],
     "Отличать объект от его редакции, закреплять состав плана и задавать способы проверки требований."),
    ([(10, "W3C PROV-DM"), (11, "Web Annotation"), (12, "C4 model")],
     "Указывать происхождение результата, конкретный раздел документа и масштаб архитектурной связи."),
    ([(13, "RFC 5322"), (14, "JMAP Mail"), (15, "A2A"), (16, "W3C ODRL")],
     "Различать письмо, тред, поручение агенту и разрешения на распространение сведений."),
    ([(17, "RFC 9110. If-Match"), (18, "CloudEvents")],
     "Проверять версию перед изменением и распознавать повторные события по источнику и идентификатору."),
    ([(19, "in-toto Statement"), (20, "SLSA Provenance")],
     "Связывать свидетельство с точным содержимым артефакта и раскрывать использованные при сборке входы."),
    ([(0, "Git. merge-base --is-ancestor")],
     "Проверять, входит ли принятый коммит в историю указанной вершины. Для результата после переписывания истории нужна дополнительная сверка."),
]:
    y = ref(y, titles, meaning)
end(y)
y = page_start(f"Рабочая Почта  /  {HEAD_SHA}", "Что хранит Desk поверх ядра",
               "Рабочая Почта ведёт миграции через goose/v3 и добавляет к ядру снимки, запуски, внешние сигналы, Claims и гибридный поиск.")
y = chain(y, [("План v2", "desk_openspec"), ("Часть R2", "work_run / eval"), ("Приёмка", "evidence / git_proof")])
y = item(y+18, "1", "Ветка, сигналы и Claims (ADR-0013)", "letter и message_task связывают тред с задачей; external_ingress, claim и claim_evidence хранят карантинные сигналы и опровержения ≠.")
y = item(y-4, "2", "Снимки, чек-листы и поиск PG17", "Checklist экспортирует ADRs и Capabilities. Гибридный поиск PG17 индексирует чанки (tsvector + pg_trgm + RRF) без private-утечек.")
y = item(y-4, "3", "Запуск, eval, передача и хуки", "work_run, handoff и critical_decision ведут право записи и A3. Работают check-write, 5 хуков (2D IFC, gitleaks/v8, AST-guard) и eval по tree_sha.")
y = item(y-4, "4", "Слияние, зоны контекста и знания", "git_proof фиксирует SHA после fast-forward или 3-way merge-tree; context_zone и project_registry изолируют проекты. jira_comment независим.")
y = note(y-2, "Ревизия, SSE и курсоры", "rev защищает запись, SSE /api/events будит Sliding Desk и watch, context --since сверяет Git, а ack двигает курсор потребителя.")
end(y)

y = page_start("Проекция  /  ADR-0014..0016", "RealityGraph и временная модель",
               "Поверх таблиц PostgreSQL и Git клиент строит детерминированный двунаправленный граф реальности.")
y = chain(y, [("Boundary C4", "Компоненты C4"), ("Intent / Work", "ADR, Spec, VRN"), ("Proof / Signal", "Diff, eval, Claims")])
y = h(y+16, "Четыре эпистемических уровня рёбер (ADR-0014)")
for key, value in [
    ("≠ Conflict (1.0)", "Опровергнутые Claims и AST-расхождения Reflexion — всегда наверху с файлом/строкой."),
    ("+ Verified (0.9)", "Подтверждённые кодом связи Reflexion, git_proof и Scenario Evidence."),
    ("• Declared (0.65)", "Контракты из architecture.yaml, frontmatter ADR и proposals OpenSpec."),
    ("? Inferred (0.25)", "Текстовые упоминания. Graph Firewall запрещает 2-hop мосты через untrusted и inferred."),
]:
    y = pair(y, key, value, 132, 12.5)
y = h(y+12, "Время и анти-хаб устойчивость (ADR-0016)")
y = paragraph(y, "Закрытые задачи сворачиваются в «Архив», хабы демпфируются (×0.15). Снимки @sha, событийный дрейф и Collision Radar защищают параллельные worktree.", size=13, leading=18)
y = note(y+10, "Единое ядро для «Связей» и Графа (G)",
         "Правый рельс (cap = 7, автоматическая линза по активному узлу defaultLensForNode, Kind Lens и Working Set) и GraphOverlay («Горизонт стола» / «Карта слоёв») читают selectForwardHorizon.")
end(y)
assert last == page
pdf.save()
print(f"Built vernier-data-model.pdf: {page} pages ({HEAD_SHA})")
