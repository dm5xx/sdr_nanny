#include "aetherpage.h"

#include <QFile>
#include <QHelpEvent>
#include <QJsonDocument>
#include <QPainter>
#include <QStandardItemModel>
#include <QToolTip>
#include <QVersionNumber>

#include "overview.h"
#include "theme.h"

AetherPicture::AetherPicture() : image(":/aether.png") {
    QFile f(":/aether.json");
    if (f.open(QIODevice::ReadOnly)) {
        const auto controls = QJsonDocument::fromJson(f.readAll()).object()["Controls"].toObject();
        for (auto i = controls.begin(); i != controls.end(); ++i) {
            const auto r = i.value().toArray();
            places[i.key()] = {r[0].toInt(), r[1].toInt(), r[2].toInt(), r[3].toInt()};
        }
    }
    auto policy = sizePolicy();
    policy.setHeightForWidth(true);
    policy.setHorizontalPolicy(QSizePolicy::Ignored); // it shrinks with the window
    setSizePolicy(policy);
    setAccessibleName(tr("Bedienfelder von AetherSDR"));
}

double AetherPicture::scale() const { return std::min(1.0, double(width()) / std::max(1, image.width())); }

int AetherPicture::heightForWidth(int w) const { return int(image.height() * std::min(1.0, double(w) / std::max(1, image.width()))); }

void AetherPicture::show(const QJsonArray &map) {
    marks.clear();
    for (const auto &x : map) {
        const auto m = x.toObject();
        const Mark mark{m["Where"].toInt(), m["Control"].toString() + ": " + m["Effect"].toString()};
        for (const auto &y : m["Marks"].toArray()) {
            auto name = y.toString();
            if (!name.endsWith('*')) {
                marks[name] = mark;
                continue;
            }
            name.chop(1);
            for (auto i = places.keyBegin(); i != places.keyEnd(); ++i)
                if (i->startsWith(name))
                    marks[*i] = mark;
        }
    }
    update();
}

void AetherPicture::paintEvent(QPaintEvent *) {
    const auto &t = Theme::now();
    QPainter p(this);
    p.setRenderHints(QPainter::Antialiasing | QPainter::SmoothPixmapTransform);
    p.scale(scale(), scale());
    p.drawPixmap(0, 0, image);
    QColor red = t.bad, dim = t.bg;
    red.setAlpha(70);
    dim.setAlpha(190);
    for (auto i = marks.begin(); i != marks.end(); ++i) {
        const QRectF r = places.value(i.key());
        if (i->where == Elsewhere)
            p.fillRect(r.adjusted(-2, -2, 2, 2), dim);
    }
    for (auto i = marks.begin(); i != marks.end(); ++i) {
        if (i->where != Nowhere)
            continue;
        const auto r = QRectF(places.value(i.key())).adjusted(-1, -1, 1, 1);
        p.fillRect(r, red);
        p.setPen(QPen(t.bad, 2));
        p.drawRoundedRect(r, 3, 3);
        p.drawLine(r.topLeft(), r.bottomRight());
        p.drawLine(r.bottomLeft(), r.topRight());
    }
}

bool AetherPicture::event(QEvent *e) {
    if (e->type() != QEvent::ToolTip)
        return QWidget::event(e);
    const auto h = static_cast<QHelpEvent *>(e);
    const auto at = (QPointF(h->pos()) / scale()).toPoint();
    for (auto i = marks.begin(); i != marks.end(); ++i)
        if (places.value(i.key()).contains(at)) {
            QToolTip::showText(h->globalPos(), i->text, this);
            return true;
        }
    QToolTip::hideText();
    return true;
}

AetherPage::AetherPage() {
    setWidgetResizable(true);
    setHorizontalScrollBarPolicy(Qt::ScrollBarAlwaysOff);
    auto page = new QWidget;
    page->setObjectName("page");
    setWidget(page);
    auto v = new QVBoxLayout(page);
    v->setContentsMargins(28, 4, 28, 24);
    v->setSpacing(12);
    auto h = new QHBoxLayout;
    h->setSpacing(12);
    h->addWidget(label(tr("Gerät"), "strong"));
    h->addWidget(device = new Combo);
    device->setAccessibleName(tr("Gerät"));
    device->setMinimumWidth(240);
    h->addStretch();
    h->addWidget(new Pill(tr("rot durchgestrichen: geht nicht"), Pill::Bad));
    h->addWidget(new Pill(tr("abgedunkelt: Sache des anderen Geräts"), Pill::Neutral));
    v->addLayout(h);
    v->addWidget(news = label({}, "warn", true));
    v->addWidget(picture = new AetherPicture);
    v->addWidget(versions = label({}, "small", true));
    auto card = new Card;
    card->box->addWidget(table = new QWidget);
    v->addWidget(card);
    v->addStretch();
    connect(device, &QComboBox::currentIndexChanged, this, [this] { choose(chosen()); });
}

void AetherPage::load(const QJsonObject &d) {
    if (d["Aether"].toArray().isEmpty()) // the engine did not answer
        return;
    const bool first = devices.isEmpty();
    const int before = chosen();
    devices = d["Aether"].toArray();
    checked = d["AetherSDR"].toString();
    const auto values = d["Values"].toObject();
    int used = -1;
    {
        const QSignalBlocker quiet(device);
        device->clear();
        QString maker;
        for (int i = 0; i < devices.size(); ++i) {
            const auto o = devices[i].toObject();
            if (o["Maker"].toString() != maker) { // a heading, not to be chosen
                maker = o["Maker"].toString();
                device->addItem(maker, -1);
                qobject_cast<QStandardItemModel *>(device->model())->item(device->count() - 1)->setFlags(Qt::NoItemFlags);
            }
            const auto key = o["Switch"].toString();
            const bool on = key.isEmpty() ? !values["kiwi"].toString().isEmpty() : values[key].toString() == "true";
            if (on && used < 0)
                used = i;
            device->addItem(o["Title"].toString() + (on ? tr("  (eingeschaltet)") : QString()), i);
        }
    }
    choose(first ? std::max(0, used) : before);
    tell();
}

int AetherPage::chosen() const { return device->count() ? device->currentData().toInt() : -1; }

void AetherPage::choose(int i) {
    if (i < 0 || i >= devices.size())
        return;
    {
        const QSignalBlocker quiet(device);
        device->setCurrentIndex(device->findData(i));
    }
    const auto map = devices[i].toObject()["Map"].toArray();
    picture->show(map);
    showMapping(table, map, {AetherPicture::Nowhere, AetherPicture::OnCard, AetherPicture::InAether, AetherPicture::Elsewhere});
}

void AetherPage::chooseReceiver(const QJsonArray &slices) {
    if (slices.isEmpty())
        return;
    auto slice = slices.first().toObject();
    for (const auto &s : slices)
        if (s.toObject()["Active"].toBool()) {
            slice = s.toObject();
            break;
        }
    int internet = -1; // its receivers have names of their own
    for (int i = 0; i < devices.size(); ++i) {
        const auto o = devices[i].toObject();
        if (o["Antennas"].toArray().contains(slice["Source"]))
            return choose(i);
        if (o["Switch"].toString().isEmpty())
            internet = i;
    }
    choose(internet);
}

void AetherPage::setInstalled(const QString &version) {
    installed = version;
    tell();
}

void AetherPage::setUnknown(const QStringList &what) {
    if (what == unknown)
        return;
    unknown = what;
    tell();
}

void AetherPage::tell() {
    versions->setText(tr("Bilder und Zuordnung: AetherSDR %1.").arg(checked) + (installed.isEmpty() ? QString() : tr(" Auf diesem Rechner installiert: %1.").arg(installed)));
    QStringList l;
    if (QVersionNumber::fromString(installed) > QVersionNumber::fromString(checked))
        l << tr("Dein AetherSDR ist neuer als das hier geprüfte. Was dort neu ist, fehlt in diesen Bildern; eine passende Fassung von SDR-Nanny kommt als Update.");
    if (!unknown.isEmpty())
        l << tr("AetherSDR hat etwas benutzt, das diese Fassung von SDR-Nanny nicht kennt: %1.").arg(unknown.join(", "));
    news->setText(l.join('\n'));
    news->setVisible(!l.isEmpty());
}
