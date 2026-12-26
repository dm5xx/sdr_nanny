#include "mappage.h"

#include <QDateTime>
#include <QDesktopServices>
#include <QHBoxLayout>
#include <QJsonArray>
#include <QPainter>
#include <QRegularExpression>
#include <QScrollArea>
#include <QUrl>

#include "theme.h"

static constexpr int most = 8;       // antennas, maxRemotes in flex/remote.go
static constexpr int cards = 30;     // more are not read anyway
static constexpr int renew = 900000; // ms

static QStringList entries(const QString &list) {
    QStringList l;
    for (const auto &e : list.split(',', Qt::SkipEmptyParts))
        if (!e.trimmed().isEmpty())
            l << e.trimmed();
    return l;
}
// NAME@address or just the address
static QString address(const QString &entry) {
    const auto at = entry.indexOf('@'), scheme = entry.indexOf("://");
    auto a = (scheme >= 0 && at > scheme ? entry : entry.mid(at + 1)).trimmed();
    if (!a.contains("://"))
        a.prepend("http://");
    while (a.endsWith('/'))
        a.chop(1);
    return a.toLower();
}

// The sign of a kind as on the map.
class Sign : public QWidget {
public:
    Sign(QString k, bool o) : kind(std::move(k)), open(o) { setFixedSize(16, 18); }

protected:
    void paintEvent(QPaintEvent *) override {
        QPainter p(this);
        p.setRenderHint(QPainter::Antialiasing);
        p.setPen(Qt::NoPen);
        drawKind(p, kind, {8, 9}, 6, open ? kindColor(kind) : Theme::now().muted);
    }

private:
    QString kind;
    bool open;
};

MapPage::MapPage() {
    auto v = new QVBoxLayout(this);
    v->setContentsMargins(28, 4, 28, 14);
    v->setSpacing(10);
    auto top = new QHBoxLayout;
    top->setSpacing(8);
    top->addWidget(search = new QLineEdit, 1);
    search->setObjectName("search");
    search->setPlaceholderText(tr("Ort, Name oder Antenne suchen"));
    search->setAccessibleName(search->placeholderText());
    search->setClearButtonEnabled(true);
    for (const char *k : {"KiwiSDR", "Web-888", "OpenWebRX"}) {
        top->addWidget(new Sign(k, true));
        auto b = new QPushButton(k);
        b->setObjectName("chip");
        b->setCheckable(true);
        b->setChecked(true);
        top->addWidget(b);
        kinds << b;
        connect(b, &QPushButton::toggled, this, &MapPage::filter);
    }
    top->addWidget(reload = new QPushButton(tr("Aktualisieren")));
    v->addLayout(top);

    auto h = new QHBoxLayout;
    h->setSpacing(14);
    h->addWidget(map = new WorldMap, 1);
    auto buttons = new QVBoxLayout(map);
    buttons->setContentsMargins(10, 10, 10, 10);
    buttons->setSpacing(6);
    const auto round = [&](const QString &text, const QString &name, auto what) {
        auto b = new QPushButton(text);
        b->setObjectName("round");
        b->setAccessibleName(name);
        b->setToolTip(name);
        b->setCursor(Qt::ArrowCursor);
        b->setFixedSize(32, 32);
        connect(b, &QPushButton::clicked, map, what);
        buttons->addWidget(b);
    };
    round("+", tr("Näher"), [this] { map->zoomBy(1.8, {map->width() / 2.0, map->height() / 2.0}); });
    round("−", tr("Weiter weg"), [this] { map->zoomBy(1 / 1.8, {map->width() / 2.0, map->height() / 2.0}); });
    round("⌂", tr("Ganze Welt"), [this] { map->showAll(); });
    buttons->addStretch();
    auto scroll = new QScrollArea;
    scroll->setWidgetResizable(true);
    scroll->setHorizontalScrollBarPolicy(Qt::ScrollBarAlwaysOff);
    scroll->setFixedWidth(316);
    auto inner = new QWidget;
    inner->setObjectName("page");
    panel = new QVBoxLayout(inner);
    panel->setContentsMargins(0, 0, 6, 0);
    panel->setSpacing(10);
    scroll->setWidget(inner);
    auto column = new QVBoxLayout;
    column->setSpacing(8);
    column->addWidget(scroll, 1);
    column->addWidget(ownNote = label(tr("Eigener Empfänger, der nicht auf der Karte steht:"), "small", true));
    column->addWidget(own = new QLineEdit);
    own->setObjectName("own");
    own->setPlaceholderText(tr("Adresse:Port, z. B. 192.168.1.50:8073"));
    own->setAccessibleName(tr("Adresse und Port eines eigenen Empfängers"));
    auto ways = new QHBoxLayout;
    ways->setSpacing(6);
    for (const char *k : {"Kiwi / Web-888", "OpenWebRX"}) {
        auto b = new QPushButton(k);
        b->setAccessibleName(tr("Als %1 hinzufügen").arg(k));
        connect(b, &QPushButton::clicked, this, [this, web = !qstrcmp(k, "OpenWebRX")] { addOwn(web ? "OpenWebRX" : "KiwiSDR"); });
        ways->addWidget(b);
    }
    column->addLayout(ways);
    own->setFixedWidth(316);
    ownNote->setFixedWidth(316);
    h->addLayout(column);
    v->addLayout(h, 1);
    v->addWidget(status = label(tr("Listen noch nicht geladen."), "small", true));

    connect(search, &QLineEdit::textChanged, this, &MapPage::filter);
    connect(reload, &QPushButton::clicked, this, [this] { ask(true); });
    connect(map, &WorldMap::picked, this, [this](const QList<Receiver> &l) {
        picked = l;
        fill();
    });
    again.setInterval(renew);
    connect(&again, &QTimer::timeout, this, [this] { ask(false); });
    fill();
}

void MapPage::showEvent(QShowEvent *) {
    ask(false);
    again.start();
}
void MapPage::hideEvent(QHideEvent *) { again.stop(); }

void MapPage::ask(bool fresh) {
    reload->setEnabled(false);
    if (all.isEmpty())
        status->setText(tr("Lädt die Listen aus dem Internet …"));
    emit wanted(fresh);
}

void MapPage::load(const QJsonObject &answer) {
    reload->setEnabled(true);
    if (const auto e = answer["Error"].toString(); !e.isEmpty()) {
        status->setText(e);
        return;
    }
    QStringList about;
    all.clear();
    for (const auto &x : answer["Parts"].toArray()) {
        const auto part = x.toObject();
        const auto list = part["Receivers"].toArray();
        const auto at = QDateTime::fromString(part["At"].toString(), Qt::ISODateWithMs).toLocalTime();
        auto text = tr("%1: %2").arg(part["Kind"].toString()).arg(list.size());
        if (const auto e = part["Error"].toString(); !e.isEmpty())
            text += tr(" (%1)").arg(e);
        if (!list.isEmpty())
            text += at.date() == QDate::currentDate() ? tr(", Stand %1 Uhr").arg(at.toString("HH:mm")) : tr(", Stand %1").arg(at.toString("dd.MM. HH:mm"));
        about << text + tr(" von %1").arg(QUrl(part["URL"].toString()).host());
        for (const auto &y : list) {
            const auto o = y.toObject();
            all << Receiver{o["Kind"].toString(), o["Name"].toString(), o["URL"].toString(), o["Place"].toString(), o["Antenna"].toString(),
                            o["SNR"].toString(), o["Why"].toString(), o["Lat"].toDouble(), o["Lon"].toDouble(), o["Lo"].toDouble(), o["Hi"].toDouble(),
                            o["Users"].toInt(), o["Places"].toInt(), o["Open"].toBool()};
        }
    }
    status->setText(about.join("   ·   ") + tr("   ·   Karte: Natural Earth"));
    for (auto &p : picked) // the numbers may have changed
        for (const auto &r : all)
            if (r.url == p.url)
                p = r;
    filter();
}

void MapPage::filter() {
    const auto words = search->text().split(' ', Qt::SkipEmptyParts);
    shown.clear();
    for (const auto &r : all) {
        const auto text = r.name + ' ' + r.place + ' ' + r.antenna + ' ' + r.url;
        if (std::any_of(kinds.begin(), kinds.end(), [&](auto b) { return b->text() == r.kind && b->isChecked(); }) &&
            std::all_of(words.begin(), words.end(), [&](const QString &w) { return text.contains(w, Qt::CaseInsensitive); }))
            shown << r;
    }
    map->setReceivers(shown);
    if (sender() == search)
        picked.clear();
    fill();
}

void MapPage::setChosen(const QString &k, const QString &o) {
    if (k == kiwi && o == openwebrx)
        return;
    kiwi = k;
    openwebrx = o;
    fill();
}

bool MapPage::isChosen(const QString &url) const {
    for (const auto &e : entries(kiwi) + entries(openwebrx))
        if (address(e) == address(url))
            return true;
    return false;
}

// The place as a word that AetherSDR can show as an antenna.
QString MapPage::antennaName(const Receiver &r, const QStringList &taken) {
    auto s = (r.place.isEmpty() ? r.name.section('|', -1) : r.place).section(',', 0, 0).toUpper();
    s.replace("Ä", "AE").replace("Ö", "OE").replace("Ü", "UE");
    QString name;
    for (const QChar c : s.normalized(QString::NormalizationForm_KD)) {
        if ((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9'))
            name += c;
        else if (!c.isMark() && !name.isEmpty() && !name.endsWith('-'))
            name += '-';
    }
    name = name.left(12);
    while (name.endsWith('-'))
        name.chop(1);
    if (name.isEmpty())
        name = "KIWI";
    auto free = name;
    for (int i = 2; taken.contains(free); i++)
        free = name + '-' + QString::number(i);
    return free;
}

void MapPage::add(const Receiver &r) {
    if (r.kind == "OpenWebRX") {
        emit changed("openwebrx", (entries(openwebrx) << r.url).join(", "));
        return;
    }
    QStringList names{"RX888", "SDRPLAY", "FTDX10", "SUNSDR", "SUNSDR-1", "SUNSDR-2", "AIRSPYHF", "DISCOVERY", "KEINE", "IC7300", "IC7110", "IC7610", "IC7760", "IC7851", "IC7800"};
    auto l = entries(kiwi);
    for (int i = 0; i < l.size(); i++) // without a name the engine calls it KIWI1, KIWI2, …
        names << (l[i].contains('@') ? l[i].section('@', 0, 0).trimmed().toUpper() : "KIWI" + QString::number(i + 1));
    emit changed("kiwi", (l << antennaName(r, names) + '@' + r.url).join(", "));
}

// Without scheme and port it is what these receivers use as delivered: http and 8073.
QString MapPage::ownAddress(const QString &typed) {
    auto s = typed.trimmed();
    for (const QChar c : s)
        if (c.isSpace() || QString(",@#\"'<>").contains(c))
            return {};
    const bool bare = !s.contains("://");
    QUrl u(bare ? "http://" + s : s, QUrl::StrictMode);
    if (!u.isValid() || u.host().isEmpty() || u.port() == 0 || (u.scheme() != "http" && u.scheme() != "https"))
        return {};
    if (bare && u.port() < 0)
        u.setPort(8073);
    auto done = u.toString(QUrl::RemoveQuery | QUrl::FullyEncoded);
    while (done.endsWith('/'))
        done.chop(1);
    return done;
}

void MapPage::addOwn(const QString &kind) {
    Receiver r;
    r.kind = kind;
    r.url = ownAddress(own->text());
    if (r.url.isEmpty()) {
        ownNote->setText(tr("Das ist keine Adresse. Schreibweise: rechner:8073"));
    } else if (isChosen(r.url)) {
        ownNote->setText(tr("Dieser Empfänger ist schon ausgewählt."));
    } else if (kind == "KiwiSDR" && !QUrl(r.url).path().isEmpty()) {
        ownNote->setText(tr("Bei Kiwi und Web-888 nur Rechner und Port angeben, ohne Pfad dahinter."));
    } else if (kind == "KiwiSDR" && entries(kiwi).size() >= most) {
        ownNote->setText(tr("Es sind schon %1 Antennen gewählt.").arg(most));
    } else {
        const auto host = QUrl(r.url).host();
        if (const auto first = host.section('.', 0, 0); first.contains(QRegularExpression("[a-z]")) && !host.contains(':'))
            r.place = first;
        else
            r.place = "KIWI";
        own->clear();
        ownNote->setText(tr("Hinzugefügt. Gilt nach „Speichern und neu starten“."));
        add(r);
    }
}

void MapPage::remove(const QString &url) {
    for (const auto &[key, list] : {std::pair{"kiwi", kiwi}, std::pair{"openwebrx", openwebrx}}) {
        auto l = entries(list);
        if (l.removeIf([&](const QString &e) { return address(e) == address(url); }))
            emit changed(key, l.join(", "));
    }
}

QWidget *MapPage::card(const Receiver &r) {
    auto c = new Card;
    c->box->setContentsMargins(14, 12, 14, 12);
    auto h = new QHBoxLayout;
    h->addWidget(new Sign(r.kind, r.open), 0, Qt::AlignTop);
    h->addWidget(label(r.name, "strong", true), 1);
    c->box->addLayout(h);
    QStringList facts{r.kind};
    if (r.places)
        facts << tr("%1 von %2 Plätzen belegt").arg(r.users).arg(r.places);
    if (r.hi > r.lo)
        facts << tr("%1 bis %2 MHz").arg(QLocale::system().toString(r.lo / 1e6, 'g', 4), QLocale::system().toString(r.hi / 1e6, 'g', 4));
    if (!r.snr.isEmpty())
        facts << tr("SNR %1 dB").arg(r.snr);
    c->box->addWidget(label(facts.join(" · "), "small", true));
    for (const auto &s : {r.place, r.antenna})
        if (!s.isEmpty())
            c->box->addWidget(label(s, "small", true));
    if (!r.open)
        c->box->addWidget(label(r.why, "warn", true));
    const auto url = r.url;
    if (r.open && !isChosen(url)) {
        const bool web = r.kind == "OpenWebRX", full = !web && entries(kiwi).size() >= most;
        auto b = new QPushButton(web ? tr("Zu OpenWebRX hinzufügen") : tr("Als RX-Antenne hinzufügen"));
        b->setObjectName("primary");
        b->setEnabled(!full);
        if (full)
            c->box->addWidget(label(tr("Es sind schon %1 Antennen gewählt.").arg(most), "warn", true));
        connect(b, &QPushButton::clicked, this, [this, r] { add(r); }, Qt::QueuedConnection); // the card goes with it
        c->box->addWidget(b);
    } else if (isChosen(url)) {
        c->box->addWidget(label(tr("Ausgewählt"), "small"));
    }
    auto b = new QPushButton(tr("Im Browser öffnen"));
    connect(b, &QPushButton::clicked, this, [url] {
        if (const QUrl u(url, QUrl::StrictMode); u.scheme() == "http" || u.scheme() == "https")
            QDesktopServices::openUrl(u);
    });
    c->box->addWidget(b);
    return c;
}

void MapPage::fill() {
    while (auto i = panel->takeAt(0)) {
        delete i->widget();
        delete i;
    }
    QSet<QString> urls;
    for (const auto &r : all)
        if (isChosen(r.url))
            urls << r.url;
    map->setChosen(urls);
    const auto chosen = entries(kiwi) + entries(openwebrx);
    if (!chosen.isEmpty()) {
        auto c = new Card(tr("Ausgewählt"));
        c->box->setContentsMargins(14, 12, 14, 12);
        for (const auto &e : chosen) {
            auto h = new QHBoxLayout;
            auto words = new QVBoxLayout;
            words->setSpacing(0);
            const auto url = address(e);
            words->addWidget(label(e.contains('@') ? e.section('@', 0, 0) : tr("OpenWebRX"), "strong"));
            words->addWidget(label(QUrl(url).authority(), "small", true));
            h->addLayout(words, 1);
            auto b = new QPushButton(tr("Entfernen"));
            b->setAccessibleName(tr("%1 entfernen").arg(e));
            connect(b, &QPushButton::clicked, this, [this, url] { remove(url); }, Qt::QueuedConnection);
            h->addWidget(b, 0, Qt::AlignTop);
            c->box->addLayout(h);
        }
        if (!openwebrx.trimmed().isEmpty())
            c->box->addWidget(label(tr("OpenWebRX-Empfänger in AetherSDR als Web-888 eintragen: dieser Rechner, Port 8074, der nächste 8075 usw."), "small", true));
        panel->addWidget(c);
    }
    const auto &list = !picked.isEmpty() ? picked : search->text().trimmed().isEmpty() ? QList<Receiver>{} : shown;
    for (const auto &r : list.first(std::min<qsizetype>(list.size(), cards)))
        panel->addWidget(card(r));
    if (list.size() > cards)
        panel->addWidget(label(tr("… und %1 weitere. Genauer suchen oder auf der Karte wählen.").arg(list.size() - cards), "small", true));
    else if (list.isEmpty())
        panel->addWidget(label(search->text().trimmed().isEmpty()
                                   ? tr("Einen Empfänger anklicken. Zahlen stehen für mehrere: anklicken zeigt sie näher.\n\n"
                                        "KiwiSDR und Web-888 werden RX-Antennen im Radio. Graue lassen nur den Browser zu.")
                                   : tr("Nichts gefunden."), "small", true));
    panel->addStretch();
}
