#include "overview.h"

#include <QGridLayout>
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

FlexCard::FlexCard() : Card(tr("Echtes FlexRadio")) {
    top->addWidget(online = new Pill);
    box->addWidget(state = label({}, "small", true));
    box->addWidget(text = label({}, "small", true));
}

void FlexCard::show(const QJsonObject &f) {
    const bool on = f["Online"].toBool();
    online->set(on ? tr("erreichbar") : tr("nicht da"), on ? Pill::Good : Pill::Neutral);
    state->setText(f["State"].toString());
    text->setText(on ? tr("In AetherSDR als zweites Radio „%1“ wählen. Es kann dort alles, was es auch direkt kann, auch senden; es gelten die Grenzen des Geräts.").arg(f["Entry"].toString()) : QString());
    text->setVisible(on);
}

BridgeCard::BridgeCard() : Card(tr("OpenWebRX für Mithörer")) {
    top->addWidget(online = new Pill);
    box->addWidget(text = label({}, "small", true));
    text->setTextInteractionFlags(Qt::TextSelectableByMouse);
    box->addWidget(state = label({}, "small", true));
}

void BridgeCard::show(const QJsonObject &b) {
    const int port = b["Port"].toInt(), n = b["Listeners"].toInt();
    online->set(n ? tr("%1 Hörer").arg(n) : tr("niemand hört zu"), n ? Pill::Good : Pill::Neutral);
    text->setText(tr("Im Browser: http://dieser-Rechner:%1. Zu hören ist der Empfänger, der in AetherSDR gewählt ist.").arg(port));
    text->setVisible(port);
    state->setText(b["State"].toString());
}

SourceCard::SourceCard(const QJsonObject &s) : Card(s["Name"].toString()) {
    top->addWidget(online = new Pill);
    box->addWidget(state = label({}, "small", true));
    auto h = new QHBoxLayout;
    h->addWidget(web = label({}, "small", true), 1);
    h->addWidget(webHint = new Hint(tr("Ist AetherSDR mit einem echten FlexRadio verbunden, kommt dieser Empfänger so dazu: in AetherSDR einen Empfänger „Web-888“ mit der IP-Adresse dieses Rechners "
                                       "und diesem Port eintragen und im Slice als RX-Antenne wählen. Gesendet wird dann mit dem Flex.")), 0, Qt::AlignTop);
    box->addLayout(h);
    controls = new QWidget;
    auto v = new QVBoxLayout(controls);
    v->setContentsMargins(0, 4, 0, 0);
    v->setSpacing(8);
    v->addLayout(pair(tr("Spitzenpegel am Wandler"), peak = label({}, "small")));
    v->addWidget(level = new Bar);
    v->addWidget(over = label(tr("Der Wandler übersteuert. Verstärkung verringern."), "error", true));
    v->addLayout(pair(tr("Verworfene Daten"), loss = label(QStringLiteral("–"), "small")));
    h = new QHBoxLayout;
    h->addWidget(gainText = label({}, "strong"));
    h->addWidget(new Hint(tr("Verstärkung vor dem Wandler, für alle Slices dieses Empfängers. Derselbe Wert wie „RF Gain“ in AetherSDR. "
                             "Die Automatik hält den Spitzenpegel in einem günstigen Bereich.")));
    h->addStretch();
    h->addWidget(label(tr("Automatik"), "small"));
    h->addWidget(automatic = new Toggle);
    automatic->setAccessibleName(tr("Verstärkung automatisch"));
    v->addLayout(h);
    v->addWidget(slider = new Slider);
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
    const int port = s["WebPort"].toInt();
    web->setText(tr("Am echten FlexRadio: Web-888, Port %1").arg(port));
    web->setVisible(port);
    webHint->setVisible(port);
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

// Only what AetherSDR has no control for is worked here; the table tells where everything else is.
TRXCard::TRXCard(const QJsonObject &t) : Card(tr("Sender %1").arg(t["Name"].toString())) {
    top->addWidget(allowed = new Pill);
    box->addWidget(state = label({}, "small", true));
    box->addWidget(mic = label({}, "small", true));
    box->addWidget(drive = new Level(tr("Drive"), tr("Aussteuerung des Sendesignals. 100 % ist volle Aussteuerung, wie bei ExpertSDR. Halber Drive ergibt etwa ein Viertel der Leistung. "
        "Bei Digimodes gleicht das Programm den Pegel aus WSJT-X und AetherSDR von selbst aus, dort zählt nur dieser Regler. In AetherSDR gibt es ihn nicht. "
        "Die Leistung stellst du dort mit „RF Power“. Der Startwert steht in den Einstellungen."), "%", 0, 100));
    box->addWidget(audio = new Level(tr("Audio-Pegel"), tr("Pegel des Tons auf dem Weg zum Gerät, für Digimodes und PC-Mikrofon. Bei Digimodes so weit zurücknehmen, dass die ALC am Gerät nicht anspricht. "
        "In AetherSDR gibt es diesen Regler nicht. „Einpegeln“ sucht ihn, hier regelst du von Hand nach, mit den Pfeiltasten in Schritten von 0,1 dB. Der Wert wird gespeichert."), "dB", -400, 200, true));
    box->addWidget(hints = label({}, "warn", true));
    more = new QPushButton(tr("Zuordnung der Regler"));
    more->setCheckable(true);
    box->addWidget(more, 0, Qt::AlignLeft);
    box->addWidget(mapped = new QWidget);
    mapped->hide();
    connect(more, &QPushButton::toggled, mapped, &QWidget::setVisible);
    connect(drive, &Level::moved, this, &TRXCard::driveMoved);
    settled = new QTimer(this);
    settled->setSingleShot(true);
    settled->setInterval(1000);
    connect(audio, &Level::moved, this, [this](int tenths) {
        problem.clear();
        byHand = tenths; // the slider itself follows a measurement started meanwhile
        settled->start();
        emit audioMoved(tenths / 10.);
    });
    connect(settled, &QTimer::timeout, this, [this] { emit levelled(byHand / 10.); });
    box->insertWidget(box->indexOf(state), lockText = label({}, "warn", true));
    box->insertWidget(box->indexOf(state), unlockButton = new QPushButton(tr("Senden wieder freigeben")), 0, Qt::AlignLeft);
    unlockButton->setObjectName("unlock");
    lockText->hide();
    unlockButton->hide();
    connect(unlockButton, &QPushButton::clicked, this, &TRXCard::unlockWanted);
    levelRow = new QWidget;
    auto row = new QHBoxLayout(levelRow);
    row->setContentsMargins(0, 0, 0, 0);
    row->setSpacing(12);
    row->addWidget(levelButton = new QPushButton(tr("Einpegeln")));
    levelButton->setObjectName("level");
    row->addWidget(levelText = label({}, "small", true), 1);
    row->addWidget(new Hint(tr("Findet den Audio-Pegel für Digimodes: hier drücken, dann in WSJT-X „Tune“ einschalten. Das Programm sendet nicht von selbst. "
        "Es beginnt leise und erhöht den Pegel, bis die Leistung nicht mehr steigt oder die ALC anspricht. Das dauert höchstens 15 Sekunden, bei zu hohem SWR endet die Sendung. "
        "Vorher „RF Power“ einstellen und „Pwr“ in WSJT-X ganz aufdrehen; beim ersten Mal an der Dummy-Load.")));
    box->insertWidget(box->indexOf(hints), levelRow);
    connect(levelButton, &QPushButton::clicked, this, [this] {
        problem.clear();
        emit levelWanted(!levelling);
    });
}

void showMapping(QWidget *to, const QJsonArray &map, const QList<int> &order) {
    qDeleteAll(to->findChildren<QWidget *>(Qt::FindDirectChildrenOnly));
    delete to->layout();
    auto g = new QGridLayout(to);
    g->setContentsMargins(0, 4, 0, 0);
    g->setHorizontalSpacing(14);
    g->setVerticalSpacing(6);
    g->setColumnStretch(1, 1);
    const struct { QString title; Pill::Kind kind; } parts[] = {{QObject::tr("In AetherSDR bedienen"), Pill::Good}, {QObject::tr("Auf der Karte in der Übersicht"), Pill::Warning},
        {QObject::tr("Ohne Funktion"), Pill::Bad}, {QObject::tr("Sache des anderen Geräts"), Pill::Neutral}};
    int row = 0;
    for (const int where : order) {
        bool first = true;
        for (const auto &x : map) {
            const auto m = x.toObject();
            if (m["Where"].toInt() != where)
                continue;
            if (first)
                g->addWidget(new Pill(parts[where].title, parts[where].kind), row++, 0, 1, 2, Qt::AlignLeft);
            first = false;
            g->addWidget(label(m["Control"].toString(), "field"), row, 0, Qt::AlignTop);
            g->addWidget(label(m["Effect"].toString(), "small", true), row++, 1);
        }
    }
}

void TRXCard::showMap(const QJsonArray &map) {
    if (map == shown)
        return;
    shown = map;
    showMapping(mapped, map, {0, 1, 2});
}

void TRXCard::show(const QJsonObject &t) {
    const bool tx = t["TX"].toBool(), ready = tx && t["Online"].toBool();
    allowed->set(tx ? tr("Senden erlaubt") : tr("Senden gesperrt"), tx ? Pill::Bad : Pill::Neutral);
    const auto say = [](QLabel *l, const QString &s) {
        l->setText(s);
        l->setVisible(!s.isEmpty());
    };
    say(state, t["State"].toString());
    say(mic, t["Mic"].toString());
    QStringList h;
    for (const auto &x : t["Hints"].toArray())
        h << "⚠  " + x.toString();
    if (!problem.isEmpty())
        h << "⚠  " + problem;
    say(hints, h.join('\n'));
    drive->setVisible(ready && t["Drive"].toInt(-1) >= 0);
    drive->show(t["Drive"].toInt());
    audio->setVisible(t["Audio"].isDouble());
    audio->show(int(std::lround(t["Audio"].toDouble() * 10)));
    const auto level = t["Level"].toObject();
    levelRow->setVisible(!level.isEmpty());
    levelling = level["Busy"].toBool();
    levelButton->setText(levelling ? tr("Abbrechen") : tr("Einpegeln"));
    levelText->setText(level["Text"].toString());
    const int before = levels, done = level["Done"].toInt();
    if (!level.isEmpty()) // it is missing while the radio is away
        levels = done;
    if (!level.isEmpty() && before >= 0 && done > before) {
        settled->stop();
        emit levelled(level["DB"].toDouble());
    }
    const auto locked = t["Locked"].toString();
    say(lockText, locked.isEmpty() ? locked : "⚠  " + locked);
    unlockButton->setVisible(!locked.isEmpty());
    const auto map = t["Map"].toArray();
    showMap(map);
    more->setVisible(!map.isEmpty());
    mapped->setVisible(!map.isEmpty() && more->isChecked());
}

void TRXCard::flush() {
    if (!settled->isActive())
        return;
    settled->stop();
    emit levelled(byHand / 10.);
}

void Overview::flush() {
    for (auto card : trxCards)
        card->flush();
}

void TRXCard::notKept(const QString &error) {
    problem = tr("Der Audio-Pegel gilt nur bis zum Neustart, Speichern ging nicht: %1").arg(error);
}

void Overview::notKept(const QString &name, const QString &error) {
    if (auto card = trxCards.value(name))
        card->notKept(error);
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
    left->addWidget(flexCard = new FlexCard);
    flexCard->hide();
    left->addWidget(bridgeCard = new BridgeCard);
    bridgeCard->hide();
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
    flexCard->hide();
    bridgeCard->hide();
    noticeFix->setText(fix);
    flush();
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
    flexCard->setVisible(info["Flex"].isObject());
    flexCard->show(info["Flex"].toObject());
    bridgeCard->setVisible(info["Bridge"].isObject());
    bridgeCard->show(info["Bridge"].toObject());
    showTRX(info["TRX"].toArray());
    showSlices(slices);
    showClients(info["Clients"].toArray());
}

void Overview::showTRX(const QJsonArray &trx) {
    if (trx.isEmpty()) {
        qDeleteAll(trxCards);
        trxCards.clear();
    }
    for (const auto &x : trx) {
        const auto t = x.toObject();
        const auto name = t["Name"].toString();
        auto &card = trxCards[name];
        if (!card) {
            trxBox->addWidget(card = new TRXCard(t));
            connect(card, &TRXCard::driveMoved, this, [this, name](int percent) { emit drive(name, percent); });
            connect(card, &TRXCard::audioMoved, this, [this, name](double db) { emit audio(name, db); });
            connect(card, &TRXCard::unlockWanted, this, [this, name] { emit unlock(name); });
            connect(card, &TRXCard::levelWanted, this, [this, name](bool on) { emit level(name, on); });
            connect(card, &TRXCard::levelled, this, [this, name](double db) { emit levelled(name, db); });
        }
        card->show(t);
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
