#include "settingspage.h"

#include <QHBoxLayout>
#include <QJsonArray>
#include <QLineEdit>
#include <QScrollArea>

SettingsPage::SettingsPage() {
    auto v = new QVBoxLayout(this);
    v->setContentsMargins(0, 4, 0, 0);
    v->setSpacing(12);
    tabs = new QWidget;
    auto t = new Flow(tabs);
    t->setContentsMargins(28, 0, 28, 0);
    t->setSpacing(6);
    v->addWidget(tabs);
    tabGroup = new QButtonGroup(this);
    pages = new QStackedWidget;
    v->addWidget(pages, 1);
    connect(tabGroup, &QButtonGroup::idClicked, pages, &QStackedWidget::setCurrentIndex);

    auto foot = new QFrame;
    footer = foot;
    foot->setObjectName("footer");
    auto h = new QHBoxLayout(foot);
    h->setContentsMargins(28, 14, 28, 14);
    h->setSpacing(10);
    h->addWidget(message = label({}, "small", true), 1);
    h->addWidget(discardButton = new QPushButton(tr("Verwerfen")));
    h->addWidget(saveButton = new QPushButton(tr("Speichern und neu starten")));
    saveButton->setObjectName("primary");
    connect(saveButton, &QPushButton::clicked, this, &SettingsPage::save);
    connect(discardButton, &QPushButton::clicked, this, &SettingsPage::discard);
}

void SettingsPage::load(const QJsonObject &d) {
    about = d;
    value = d["Defaults"].toObject();
    const auto file = d["Values"].toObject();
    for (auto i = file.begin(); i != file.end(); ++i)
        value[i.key()] = i.value();
    saved = value;
    error.clear();
    QStringList l;
    for (const auto &x : d["Unknown"].toArray())
        l << x.toString();
    unknown = l.join("; ");
    const int at = std::max(0, pages->currentIndex());
    while (pages->count())
        delete pages->widget(0);
    for (auto b : tabGroup->buttons())
        delete b;
    int n = 0;
    for (const auto &x : d["Groups"].toArray()) {
        const auto g = x.toObject();
        auto b = new QPushButton(g["Title"].toString());
        b->setObjectName("tab");
        b->setCheckable(true);
        tabs->layout()->addWidget(b);
        tabGroup->addButton(b, n++);
        pages->addWidget(group(g));
    }
    if (n) {
        pages->setCurrentIndex(std::min(at, n - 1));
        tabGroup->button(pages->currentIndex())->setChecked(true);
    }
    refresh();
}

QWidget *SettingsPage::group(const QJsonObject &g) {
    auto scroll = new QScrollArea;
    scroll->setWidgetResizable(true);
    scroll->setHorizontalScrollBarPolicy(Qt::ScrollBarAlwaysOff);
    auto page = new QWidget;
    page->setObjectName("page");
    auto v = new QVBoxLayout(page);
    v->setContentsMargins(28, 0, 28, 20);
    auto card = new Card;
    card->box->setSpacing(12);
    v->addWidget(card);
    v->addStretch();
    if (const auto note = g["Note"].toString(); !note.isEmpty())
        card->box->addWidget(label(note, "small", true));
    for (const auto &x : g["Fields"].toArray()) {
        const auto f = x.toObject();
        if (card->box->count())
            card->box->addWidget(rule());
        auto h = new QHBoxLayout;
        h->setSpacing(10);
        auto words = new QVBoxLayout;
        words->setSpacing(2);
        words->addWidget(label(f["Label"].toString(), "field"));
        if (const auto help = f["Help"].toString(); !help.isEmpty())
            words->addWidget(label(help, "small", true));
        h->addLayout(words, 1);
        auto e = editor(f);
        e->setObjectName(f["Key"].toString());
        e->setAccessibleName(f["Label"].toString());
        h->addWidget(e, 0, Qt::AlignVCenter);
        auto unit = label(qobject_cast<Level *>(e) ? QString() : f["Unit"].toString(), "small"); // also empty: the fields stay in line
        unit->setFixedWidth(30);
        h->addWidget(unit);
        card->box->addLayout(h);
    }
    scroll->setWidget(page);
    return scroll;
}

QWidget *SettingsPage::editor(const QJsonObject &f) {
    const auto key = f["Key"].toString();
    const auto now = value[key].toString();
    const int kind = f["Kind"].toInt();
    if (kind == Switch) {
        auto t = new Toggle(f["Transmit"].toBool());
        t->setChecked(now == "true");
        connect(t, &Toggle::toggled, this, [this, key](bool on) { set(key, on ? "true" : "false"); });
        return t;
    }
    auto options = f["Options"].toArray();
    if (f["Unit"].toString() == "%") {
        auto l = new Level({}, {}, "%", 0, 100);
        l->setFixedWidth(280);
        l->show(now.toInt());
        connect(l, &Level::moved, this, [this, key](int v) { set(key, QString::number(v)); });
        return l;
    }
    if ((kind == Text || kind == Secret) && options.isEmpty()) {
        auto e = new QLineEdit(now);
        if (kind == Secret)
            e->setEchoMode(QLineEdit::Password);
        e->setFixedWidth(280);
        e->setPlaceholderText(tr("nicht gesetzt"));
        connect(e, &QLineEdit::textChanged, this, [this, key](const QString &s) { set(key, s.trimmed()); });
        return e;
    }
    auto c = new Combo;
    c->setFixedWidth(280);
    if (kind >= Serial && options.isEmpty())
        options.append(QJsonObject{{"Value", ""}, {"Label", tr("nicht benutzt")}});
    for (const auto &o : options)
        c->addItem(o.toObject()["Label"].toString(), o.toObject()["Value"].toString());
    const char *lists[] = {"", "", "", "Serial", "Outputs", "Inputs"};
    if (kind >= Serial)
        for (const auto &x : about[QLatin1String(lists[kind])].toArray())
            if (const auto s = x.toString().simplified(); !s.isEmpty() && c->findData(s) < 0)
                c->addItem(s, s);
    const int at = c->findData(now, Qt::UserRole, Qt::MatchFixedString); // com5 is COM5
    if (at < 0)
        c->addItem(now, now);
    c->setCurrentIndex(at < 0 ? c->count() - 1 : at);
    if (kind != Choice) {
        c->setEditable(true);
        c->setInsertPolicy(QComboBox::NoInsert);
        c->lineEdit()->setCursorPosition(0);
    }
    // A label stands for its value; anything else is the value itself.
    connect(c, &QComboBox::currentTextChanged, this, [this, key, c](const QString &s) {
        const int i = c->findText(s.trimmed(), Qt::MatchFixedString);
        set(key, i >= 0 ? c->itemData(i).toString() : s.trimmed());
    });
    return c;
}

void SettingsPage::set(const QString &key, const QString &v) {
    value[key] = v;
    error.clear();
    refresh();
}

QJsonObject SettingsPage::changes() const {
    QJsonObject c;
    for (auto i = value.begin(); i != value.end(); ++i)
        if (i.value() != saved[i.key()])
            c[i.key()] = i.value();
    return c;
}

bool SettingsPage::uses(const QJsonObject &g, const QJsonObject &values) {
    const auto key = g["Switch"].toString();
    return key.isEmpty() || values[key].toString() == "true";
}

bool SettingsPage::anyDevice() const {
    for (const auto &g : groups())
        if (!g.toObject()["Switch"].toString().isEmpty() && uses(g.toObject(), value))
            return true;
    return false;
}

void SettingsPage::put(const QString &key, const QString &v) {
    if (auto e = findChild<QLineEdit *>(key))
        e->setText(v);
    else
        set(key, v);
}

void SettingsPage::keep(const QString &key, const QString &v) {
    const bool touched = value[key] != saved[key];
    saved[key] = v;
    if (!touched)
        put(key, v);
    refresh();
    emit changed();
}

void SettingsPage::openGroup(const QString &title) {
    for (auto b : tabGroup->buttons())
        if (b->text() == title)
            b->click();
}

// Also a device that is switched on again with its transmitting still allowed.
QStringList SettingsPage::newTransmitters(const QJsonObject &file) const {
    QStringList l;
    auto next = file["Defaults"].toObject();
    for (const auto &o : {file["Values"].toObject(), changes()})
        for (auto i = o.begin(); i != o.end(); ++i)
            next[i.key()] = i.value();
    const auto may = [](const QJsonObject &g, const QString &key, const QJsonObject &v) { return uses(g, v) && v[key].toString() == "true"; };
    for (const auto &g : about["Groups"].toArray())
        for (const auto &f : g.toObject()["Fields"].toArray())
            if (const auto key = f.toObject()["Key"].toString(); f.toObject()["Transmit"].toBool() && may(g.toObject(), key, next) && !may(g.toObject(), key, saved))
                l << g.toObject()["Title"].toString();
    return l;
}

void SettingsPage::showError(const QString &text) {
    error = text;
    refresh();
}

void SettingsPage::setBusy(bool b) {
    busy = b;
    refresh();
}

void SettingsPage::refresh() {
    int first = -1, n0 = 0;
    for (const auto &g : groups()) {
        auto b = tabGroup->button(n0);
        const bool on = uses(g.toObject(), value);
        b->setVisible(on);
        if (on && first < 0)
            first = n0;
        n0++;
    }
    if (auto b = tabGroup->checkedButton(); first >= 0 && (!b || b->isHidden()))
        tabGroup->button(first)->click();
    const auto n = changes().size();
    saveButton->setEnabled((n || !unknown.isEmpty()) && !busy);
    discardButton->setEnabled(n && !busy);
    if (!error.isEmpty())
        message->setText(error);
    else if (!unknown.isEmpty())
        message->setText(tr("Unbekannte Zeilen in der Datei: %1. Speichern setzt ein # davor, dann startet das Programm wieder.").arg(unknown));
    else if (n)
        message->setText((n == 1 ? tr("1 Änderung.") : tr("%1 Änderungen.").arg(n)) +
                         tr(" Gilt nach dem Neustart des Funkteils. Die Verbindung zu AetherSDR bricht dabei kurz ab."));
    else
        message->setText(tr("Gespeichert in %1").arg(about["Conf"].toString()));
    const char *look = error.isEmpty() ? "small" : "error";
    if (message->objectName() != QLatin1String(look)) {
        message->setObjectName(look);
        message->setStyleSheet(" "); // has the style sheet looked at again
        message->setStyleSheet({});
    }
    emit changed();
}
