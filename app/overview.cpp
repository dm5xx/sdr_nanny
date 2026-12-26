#include "overview.h"

#include <QHBoxLayout>
#include <QLocale>
#include <QPushButton>
#include <cmath>

static const QLocale german(QLocale::German);

QString frequency(double hz) {
    const auto n = qint64(std::llround(hz));
    return german.toString(n / 1000) + QStringLiteral(",%1 kHz").arg(n % 1000, 3, 10, QLatin1Char('0'));
}

// S9 is -73 dBm on short wave and -93 dBm above 30 MHz.
QString sUnits(double dbm, double hz) {
    const double over = dbm + (hz >= 30e6 ? 93 : 73);
    if (over >= 1)
        return QStringLiteral("S9+%1").arg(std::lround(over));
    return QStringLiteral("S%1").arg(std::max(0L, 9 + std::lround(over / 6)));
}

static QHBoxLayout *pair(const QString &name, QLabel *value) {
    auto h = new QHBoxLayout;
    h->addWidget(label(name, "small"), 1);
    h->addWidget(value);
    return h;
}

SourceCard::SourceCard(const QJsonObject &s) : Card(s["Name"].toString()) {
    top->addWidget(online = new Pill);
    box->addWidget(state = label({}, "small", true));
    controls = new QWidget;
    auto v = new QVBoxLayout(controls);
    v->setContentsMargins(0, 4, 0, 0);
    v->setSpacing(8);
    v->addLayout(pair(tr("Spitzenpegel am Wandler"), peak = label({}, "small")));
    v->addWidget(level = new Bar);
    v->addWidget(over = label(tr("Der Wandler übersteuert. Verstärkung verringern."), "error", true));
    v->addLayout(pair(tr("Verworfene Daten"), loss = label(QStringLiteral("–"), "small")));
    auto h = new QHBoxLayout;
    h->addWidget(gainText = label({}, "strong"), 1);
    h->addWidget(label(tr("Automatik"), "small"));
    h->addWidget(automatic = new Toggle);
    automatic->setAccessibleName(tr("Verstärkung automatisch"));
    v->addLayout(h);
    v->addWidget(slider = new QSlider(Qt::Horizontal));
    slider->setAccessibleName(tr("Verstärkung in dB"));
    slider->setRange(s["Lo"].toInt(), s["Hi"].toInt());
    box->addWidget(controls);
    connect(slider, &QSlider::valueChanged, this, [this](int db) { // only by the user: show() blocks the signal
        hold.start();
        automatic->setChecked(false);
        gainText->setText(tr("Verstärkung  %1 dB").arg(db));
        emit gain(db);
    });
    connect(automatic, &Toggle::clicked, this, [this](bool on) {
        hold.start();
        on ? emit autoGain() : emit gain(slider->value());
    });
}

void SourceCard::show(const QJsonObject &s) {
    const bool on = s["Online"].toBool(), direct = s["Direct"].toBool();
    online->set(on ? tr("Empfang") : tr("nicht da"), on ? Pill::Good : Pill::Neutral);
    QString text = s["State"].toString();
    if (text.isEmpty())
        text = tr("sucht …");
    if (direct)
        text += s["Remote"].toBool() ? tr("\nEin Platz dort wird nur beim Zuhören belegt.") : tr("\nVerstärkung am Gerät einstellen.");
    state->setText(text);
    controls->setVisible(!direct);
    const double db = s["PeakDBFS"].toDouble();
    peak->setText(on ? QStringLiteral("%1 dBFS").arg(std::lround(db)) : QStringLiteral("–"));
    const bool alarm = on && !direct && db > -2;
    level->set(on ? (db + 80) / 80 : 0, alarm);
    over->setVisible(alarm);
    const double b = s["Blocks"].toDouble(), l = s["Lost"].toDouble();
    const bool counted = blocks >= 0 && b > blocks;
    loss->setText(counted ? german.toString(100 * (l - lost) / (b - blocks), 'f', 1) + " %" : QStringLiteral("–"));
    blocks = b;
    lost = l;
    if (slider->isSliderDown() || (hold.isValid() && hold.elapsed() < 1500))
        return;
    const QSignalBlocker quiet(slider);
    slider->setValue(int(std::lround(s["Gain"].toDouble())));
    gainText->setText(tr("Verstärkung  %1 dB").arg(slider->value()));
    automatic->setChecked(s["AutoGain"].toBool());
}

Overview::Overview() {
    setWidgetResizable(true);
    setHorizontalScrollBarPolicy(Qt::ScrollBarAlwaysOff);
    auto page = new QWidget;
    page->setObjectName("page");
    setWidget(page);
    auto v = new QVBoxLayout(page);
    v->setContentsMargins(28, 4, 28, 24);
    v->setSpacing(16);

    notice = new Card;
    auto n = static_cast<Card *>(notice)->box;
    n->addWidget(noticeText = label({}, "strong", true));
    noticeText->setTextInteractionFlags(Qt::TextSelectableByMouse);
    noticeButtons = new QWidget;
    auto h = new QHBoxLayout(noticeButtons);
    h->setContentsMargins(0, 6, 0, 0);
    auto fix = noticeFix = new QPushButton, again = new QPushButton(tr("Neu starten"));
    fix->setObjectName("primary");
    h->addWidget(fix);
    h->addWidget(again);
    h->addStretch();
    n->addWidget(noticeButtons);
    connect(fix, &QPushButton::clicked, this, &Overview::repair);
    connect(again, &QPushButton::clicked, this, &Overview::restart);
    v->addWidget(notice);
    notice->hide();

    auto columns = new QHBoxLayout;
    columns->setSpacing(16);
    for (auto c : {&left, &right}) {
        *c = new QVBoxLayout;
        (*c)->setSpacing(16);
        columns->addLayout(*c, 1);
    }
    v->addLayout(columns);
    v->addStretch();
    left->addStretch();
    right->addLayout(trxBox = new QVBoxLayout);
    trxBox->setSpacing(16);

    sliceCard = new Card(tr("Slices"));
    sliceBox = sliceCard->box;
    sliceBox->addWidget(noSlices = label(tr("Keine offen. Sie erscheinen, sobald AetherSDR verbunden ist."), "small", true));
    right->addWidget(sliceCard);
    clientCard = new Card(tr("Verbundene Programme"));
    clientCard->box->addWidget(clientText = label({}, "small", true));
    right->addWidget(clientCard);
    right->addStretch();
    clear({});
}

void Overview::clear(const QString &error, const QString &fix) {
    noticeFix->setText(fix);
    qDeleteAll(sources);
    sources.clear();
    showTRX({});
    showSlices({});
    showClients({});
    notice->setVisible(!error.isEmpty());
    noticeButtons->setVisible(true);
    noticeText->setText(error);
}

void Overview::show(const QJsonObject &info, const QJsonArray &slices) {
    notice->setVisible(!info["Online"].toBool());
    noticeButtons->hide();
    noticeText->setText(tr("Noch kein Empfänger gefunden. AetherSDR sieht das Radio „%1“ erst, wenn einer eingeschaltet und angesteckt ist. "
                           "Das Programm sucht weiter.").arg(info["Name"].toString()));
    for (const auto &x : info["Sources"].toArray()) {
        const auto s = x.toObject();
        const auto name = s["Name"].toString();
        auto &card = sources[name];
        if (!card) {
            card = new SourceCard(s);
            left->insertWidget(left->count() - 1, card);
            connect(card, &SourceCard::gain, this, [this, name](double db) { emit gain(name, db); });
            connect(card, &SourceCard::autoGain, this, [this, name] { emit autoGain(name); });
        }
        card->show(s);
    }
    showTRX(info["TRX"].toArray());
    showSlices(slices);
    showClients(info["Clients"].toArray());
}

void Overview::showTRX(const QJsonArray &trx) {
    if (trx == trxShown)
        return;
    trxShown = trx;
    qDeleteAll(trxCards);
    trxCards.clear();
    for (const auto &x : trx) {
        const auto t = x.toObject();
        auto c = new Card(tr("Sender %1").arg(t["Name"].toString()));
        const bool tx = t["TX"].toBool();
        c->top->addWidget(new Pill(tx ? tr("Senden erlaubt") : tr("Senden gesperrt"), tx ? Pill::Bad : Pill::Neutral));
        for (const char *k : {"State", "Mic"})
            if (const auto s = t[QLatin1String(k)].toString(); !s.isEmpty())
                c->box->addWidget(label(s, "small", true));
        for (const auto &hint : t["Hints"].toArray())
            c->box->addWidget(label("⚠  " + hint.toString(), "warn", true));
        trxBox->addWidget(c);
        trxCards << c;
    }
}

void Overview::showSlices(const QJsonArray &slices) {
    noSlices->setVisible(slices.isEmpty());
    while (rows.size() > slices.size())
        delete rows.takeLast().all;
    while (rows.size() < slices.size()) {
        Row r;
        r.all = new QWidget;
        auto h = new QHBoxLayout(r.all);
        h->setContentsMargins(0, 4, 0, 4);
        h->setSpacing(12);
        h->addWidget(r.letter = label({}, "letter"), 0, Qt::AlignTop);
        r.letter->setFixedSize(34, 34);
        r.letter->setAlignment(Qt::AlignCenter);
        auto v = new QVBoxLayout;
        v->setSpacing(4);
        h->addLayout(v, 1);
        auto a = new QHBoxLayout, b = new QHBoxLayout;
        a->addWidget(r.dial = label({}, "dial"), 1);
        a->addWidget(r.tx = new Pill);
        b->addWidget(r.mode = label({}, "small"), 1);
        b->addWidget(r.meter = label({}, "small"));
        v->addLayout(a);
        v->addLayout(b);
        v->addWidget(r.bar = new Bar);
        sliceBox->addWidget(r.all);
        rows << r;
    }
    for (int i = 0; i < rows.size(); i++) {
        const auto s = slices[i].toObject();
        const Row &r = rows[i];
        const double hz = s["Freq"].toDouble(), dbm = s["DBm"].toDouble();
        const auto tx = s["TX"].toString();
        r.letter->setText(s["Letter"].toString());
        r.dial->setText(frequency(hz));
        r.mode->setText(s["Mode"].toString() + "  ·  " + s["Source"].toString());
        r.meter->setText(QStringLiteral("%1   %2 dBm").arg(sUnits(dbm, hz)).arg(std::lround(dbm)));
        r.bar->set((dbm + 127) / 114);
        r.tx->setVisible(!tx.isEmpty());
        r.tx->set("TX " + tx, Pill::Bad);
    }
}

void Overview::showClients(const QJsonArray &clients) {
    QStringList l;
    for (const auto &c : clients)
        l << c.toString();
    clientText->setText(l.isEmpty() ? tr("Noch keine") : l.join('\n'));
}
