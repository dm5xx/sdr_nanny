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
    v->addWidget(card = new Card);
    v->addStretch();
    setWidget(page);
}

void DevicesPage::refresh() {
    if (const auto groups = settings->groups(); groups != shown) {
        shown = groups;
        rows.clear();
        delete list;
        card->box->addWidget(list = new QWidget);
        auto v = new QVBoxLayout(list);
        v->setContentsMargins(0, 0, 0, 0);
        v->setSpacing(12);
        for (const auto &x : groups) {
            const auto g = x.toObject();
            const auto key = g["Switch"].toString(), title = g["Title"].toString();
            if (key.isEmpty())
                continue;
            if (!rows.isEmpty())
                v->addWidget(rule());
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
            v->addLayout(h);
            rows << Row{key, b, t};
        }
    }
    for (const auto &r : rows) {
        const bool on = settings->get(r.key) == "true";
        r.on->setChecked(on);
        r.configure->setVisible(on);
    }
}
