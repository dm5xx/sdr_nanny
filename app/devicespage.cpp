#include "devicespage.h"

DevicesPage::DevicesPage(SettingsPage *s) : settings(s) {
    setWidgetResizable(true);
    setHorizontalScrollBarPolicy(Qt::ScrollBarAlwaysOff);
    auto page = new QWidget;
    page->setObjectName("page");
    auto v = new QVBoxLayout(page);
    v->setContentsMargins(28, 4, 28, 20);
    v->setSpacing(12);
    v->addWidget(label(tr("Nur eingeschaltete Geräte werden gesucht. Empfänger im Internet stehen auf der Weltkarte."), "small", true));
    v->addLayout(box = new QVBoxLayout);
    v->addStretch();
    setWidget(page);
}

void DevicesPage::build() {
    makers.clear();
    delete list;
    box->addWidget(list = new QWidget);
    auto v = new QVBoxLayout(list);
    v->setContentsMargins(0, 0, 0, 0);
    v->setSpacing(6);
    for (const auto &x : shown) {
        const auto g = x.toObject();
        const auto key = g["Switch"].toString(), title = g["Title"].toString(), maker = g["Maker"].toString();
        if (key.isEmpty())
            continue;
        if (makers.isEmpty() || makers.last().name != maker) {
            auto head = new QPushButton;
            head->setObjectName("fold");
            head->setCheckable(true);
            auto body = new Card;
            body->box->setSpacing(12);
            v->addWidget(head);
            v->addWidget(body);
            makers << Maker{maker, head, body, {}};
            connect(head, &QPushButton::clicked, this, [this, maker](bool open) {
                opened[maker] = open;
                refresh();
            });
        }
        auto &m = makers.last();
        if (!m.rows.isEmpty())
            m.body->box->addWidget(rule());
        auto h = new QHBoxLayout;
        h->setSpacing(14);
        auto words = new QVBoxLayout;
        words->setSpacing(2);
        words->addWidget(label(title, "strong"));
        words->addWidget(label(g["Note"].toString(), "small", true));
        h->addLayout(words, 1);
        auto b = new QPushButton(tr("Einstellen"));
        b->setAccessibleName(tr("%1 einstellen").arg(title));
        connect(b, &QPushButton::clicked, this, [this, title] { emit configure(title); });
        h->addWidget(b, 0, Qt::AlignVCenter);
        auto t = new Toggle;
        t->setObjectName(key);
        t->setAccessibleName(title);
        connect(t, &Toggle::clicked, this, [this, key](bool on) { settings->put(key, on ? "true" : "false"); });
        h->addWidget(t, 0, Qt::AlignVCenter);
        m.body->box->addLayout(h);
        m.rows << Row{key, title, b, t};
    }
}

void DevicesPage::refresh() {
    if (const auto groups = settings->groups(); groups != shown) {
        shown = groups;
        build();
    }
    for (const auto &m : makers) {
        QStringList on, all;
        for (const auto &r : m.rows) {
            const bool is = settings->get(r.key) == "true";
            r.on->setChecked(is);
            r.configure->setVisible(is);
            all << r.title;
            if (is)
                on << r.title;
        }
        const bool open = opened.value(m.name, !on.isEmpty()); // by itself only with a device that is switched on
        m.head->setChecked(open);
        m.body->setVisible(open);
        m.head->setText(QString(open ? "▾  " : "▸  ") + m.name + (on.isEmpty() ? QString() : tr("   –   eingeschaltet: %1").arg(on.join(", "))));
        m.head->setAccessibleName(m.name);
        m.head->setAccessibleDescription(open ? tr("aufgeklappt") : tr("zugeklappt"));
        m.head->setToolTip(all.join(", "));
    }
}
