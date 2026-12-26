#include "worldmap.h"

#include <QDataStream>
#include <QFile>
#include <QHash>
#include <QHelpEvent>
#include <QPainter>
#include <QToolTip>
#include <cmath>
#include <numbers>

#include "theme.h"

static constexpr double closest = 120000; // pixels per world: about 330 m per pixel, the grid of world.bin
static constexpr double detail = 3000;    // from here on the fine borders
static constexpr double cell = 38;        // pixels; two groups that touch are never further apart
static constexpr int listed = 8;          // groups up to this size are listed at once

static QPointF project(double lat, double lon) {
    const double r = std::clamp(lat, -85.0, 85.0) * std::numbers::pi / 180;
    return {lon / 360 + 0.5, 0.5 - std::log(std::tan(std::numbers::pi / 4 + r / 2)) / (2 * std::numbers::pi)};
}

QColor kindColor(const QString &kind) {
    const Theme &t = Theme::now();
    return kind == "KiwiSDR" ? t.accent : kind == "Web-888" ? t.web888 : t.openwebrx;
}

void drawKind(QPainter &p, const QString &kind, QPointF c, double r, const QColor &color) {
    p.setBrush(color);
    if (kind == "KiwiSDR")
        p.drawEllipse(c, r, r);
    else if (kind == "Web-888")
        p.drawRect(QRectF(c.x() - r * 0.88, c.y() - r * 0.88, r * 1.76, r * 1.76));
    else
        p.drawPolygon(QPolygonF{{c.x(), c.y() - r * 1.2}, {c.x() + r * 1.2, c.y()}, {c.x(), c.y() + r * 1.2}, {c.x() - r * 1.2, c.y()}});
}

// See tools/gen_map.py for the file.
WorldMap::WorldMap() {
    setFocusPolicy(Qt::StrongFocus);
    setMouseTracking(true);
    setMinimumSize(320, 240);
    setAccessibleName(tr("Weltkarte der Empfänger"));
    QFile f(":/world.bin");
    if (!f.open(QIODevice::ReadOnly))
        return;
    QDataStream s(&f);
    s.setByteOrder(QDataStream::LittleEndian);
    const auto point = [&s] {
        qint16 lon = 0, lat = 0;
        s >> lon >> lat;
        return project(lat * 180.0 / 32767, lon * 180.0 / 32767);
    };
    quint16 n = 0;
    s >> n;
    while (n-- && s.status() == QDataStream::Ok) {
        Country c;
        quint8 length = 0, from = 0;
        s >> length;
        QByteArray name(length, 0);
        s.readRawData(name.data(), length);
        c.name = QString::fromUtf8(name);
        c.label = point();
        quint16 rings = 0;
        s >> from >> rings;
        c.from = from / 10.0;
        while (rings-- && s.status() == QDataStream::Ok) {
            quint16 points = 0;
            s >> points;
            QPolygonF fine, coarse;
            while (points--) {
                fine << point();
                if (coarse.isEmpty() || QLineF(coarse.last(), fine.last()).length() > 0.6 / detail)
                    coarse << fine.last();
            }
            c.fine.addPolygon(fine);
            c.fine.closeSubpath();
            if (coarse.size() > 2) {
                c.coarse.addPolygon(coarse);
                c.coarse.closeSubpath();
            }
        }
        c.box = c.fine.boundingRect();
        countries << c;
    }
}

void WorldMap::setReceivers(const QList<Receiver> &l) {
    all = l;
    where.clear();
    for (const auto &r : all)
        where << project(r.lat, r.lon);
    groupedAt = 0;
    moved();
}

void WorldMap::setChosen(const QSet<QString> &urls) {
    chosen = urls;
    update();
}

QPointF WorldMap::screen(double lat, double lon) const { return toScreen(project(lat, lon)); }

void WorldMap::showAll() {
    zoom = 0;
    centre = {0.5, 0.42};
    world = {};
    moved();
}

void WorldMap::zoomBy(double factor, QPointF at) {
    const QPointF middle(width() / 2.0, height() / 2.0);
    const QPointF fixed = centre + (at - middle) / zoom;
    zoom = std::clamp(zoom * factor, double(width()), closest);
    centre = fixed - (at - middle) / zoom;
    world = {};
    moved();
}

// moved keeps the view on the world and groups the receivers anew.
void WorldMap::moved() {
    if (width() <= 0 || height() <= 0)
        return;
    const double before = zoom;
    zoom = std::clamp(zoom, double(width()), std::max(closest, double(width())));
    const double w = width() / zoom / 2, h = height() / zoom / 2;
    const QPointF old = centre;
    centre.setX(w >= 0.5 ? 0.5 : std::clamp(centre.x(), w, 1 - w));
    centre.setY(h >= 0.5 ? 0.5 : std::clamp(centre.y(), h, 1 - h));
    if (centre != old || zoom != before)
        world = {};

    if (groupedAt != zoom)
        regroup();
    update();
}

// regroup joins what would overlap on the screen; dragging changes nothing about it.
void WorldMap::regroup() {
    groupedAt = zoom;
    groups.clear();
    for (int i = 0; i < all.size(); i++)
        groups << Group{where[i], {i}, 6};
    const auto cellOf = [this](QPointF at) { return QPoint(int(at.x() * zoom / cell), int(at.y() * zoom / cell)); };
    for (bool again = true; again;) { // a joined group is larger and may touch the next one
        again = false;
        QHash<QPoint, QList<int>> cells;
        for (int i = 0; i < groups.size(); i++)
            cells[cellOf(groups[i].at)] << i;
        for (int i = 0; i < groups.size(); i++) {
            auto &a = groups[i];
            const QPoint c = cellOf(a.at);
            for (int n = 0; n < 9 && !a.members.isEmpty(); n++)
                for (int k : cells.value(c + QPoint(n % 3 - 1, n / 3 - 1))) {
                    auto &b = groups[k];
                    if (k == i || b.members.isEmpty() || QLineF(a.at, b.at).length() * zoom > a.radius + b.radius + 2)
                        continue;
                    const double x = a.members.size(), y = b.members.size();
                    a.at = (a.at * x + b.at * y) / (x + y);
                    a.members += b.members;
                    a.radius = std::min(18.0, 10 + 2.2 * std::log2(x + y));
                    b.members.clear();
                    again = true;
                }
        }
        groups.removeIf([](const Group &g) { return g.members.isEmpty(); });
    }
}

void WorldMap::drawWorld(QPainter &p) {
    const Theme &t = Theme::now();
    p.fillRect(rect(), t.field);
    p.setRenderHint(QPainter::Antialiasing);
    const QRectF seen(centre.x() - width() / zoom / 2, centre.y() - height() / zoom / 2, width() / zoom, height() / zoom);
    p.save();
    p.translate(width() / 2.0, height() / 2.0);
    p.scale(zoom, zoom);
    p.translate(-centre);
    QPen border(t.line, 1);
    border.setCosmetic(true);
    p.setPen(border);
    p.setBrush(t.card);
    for (const auto &c : countries)
        if (c.box.intersects(seen))
            p.drawPath(zoom < detail ? c.coarse : c.fine);
    p.restore();

    QFont f = font();
    f.setPixelSize(11);
    p.setFont(f);
    p.setPen(t.muted);
    const double level = std::log2(zoom / 256);
    QList<QRectF> taken;
    for (const auto &c : countries) {
        if (c.from > level || !seen.contains(c.label))
            continue;
        QRectF r(QPointF(), QSizeF(QFontMetricsF(f).horizontalAdvance(c.name) + 8, 16));
        r.moveCenter(toScreen(c.label));
        if (std::any_of(taken.begin(), taken.end(), [&](const QRectF &o) { return o.intersects(r); }))
            continue;
        taken << r;
        p.drawText(r, Qt::AlignCenter, c.name);
    }
}

void WorldMap::paintEvent(QPaintEvent *) {
    const Theme &t = Theme::now();
    const double dpr = devicePixelRatioF();
    if (world.isNull() || world.size() != (QSizeF(size()) * dpr).toSize() || worldColor != t.field.rgb()) {
        world = QPixmap((QSizeF(size()) * dpr).toSize());
        world.setDevicePixelRatio(dpr);
        worldColor = t.field.rgb();
        QPainter w(&world);
        drawWorld(w);
    }
    QPainter p(this);
    p.drawPixmap(0, 0, world);
    p.setRenderHint(QPainter::Antialiasing);
    QFont f = font();
    f.setPixelSize(12);
    f.setBold(true);
    p.setFont(f);
    for (const auto &g : groups) {
        const QPointF at = toScreen(g.at);
        if (!QRectF(rect()).adjusted(-30, -30, 30, 30).contains(at))
            continue;
        bool open = false, mine = false;
        for (int i : g.members) {
            open |= all[i].open;
            mine |= chosen.contains(all[i].url);
        }
        if (mine) {
            p.setPen(QPen(t.text, 2));
            p.setBrush(Qt::NoBrush);
            p.drawEllipse(at, g.radius + 5, g.radius + 5);
        }
        if (g.members.size() == 1) {
            const auto &r = all[g.members[0]];
            p.setPen(QPen(t.field, 1.5));
            drawKind(p, r.kind, at, g.radius, r.open ? kindColor(r.kind) : t.muted);
        } else {
            p.setPen(QPen(open ? t.accent : t.muted, 1.5));
            p.setBrush(t.side);
            p.drawEllipse(at, g.radius, g.radius);
            p.setPen(open ? t.text : t.muted);
            p.drawText(QRectF(at.x() - 20, at.y() - 10, 40, 20), Qt::AlignCenter, QString::number(g.members.size()));
        }
    }
    p.setBrush(Qt::NoBrush);
    p.setPen(QPen(hasFocus() ? t.accent : t.line, 1));
    p.drawRect(QRectF(rect()).adjusted(0.5, 0.5, -0.5, -0.5));
}

void WorldMap::resizeEvent(QResizeEvent *) {
    world = {};
    moved();
}

const WorldMap::Group *WorldMap::groupAt(QPointF at) const {
    const Group *best = nullptr;
    double least = 1e9;
    for (const auto &g : groups)
        if (const double d = QLineF(toScreen(g.at), at).length() - g.radius; d < 4 && d < least) {
            best = &g;
            least = d;
        }
    return best;
}

void WorldMap::mousePressEvent(QMouseEvent *e) {
    if (e->button() == Qt::LeftButton) {
        pressed = last = e->position();
        dragging = false;
    }
}

void WorldMap::mouseMoveEvent(QMouseEvent *e) {
    if (!(e->buttons() & Qt::LeftButton)) {
        setCursor(groupAt(e->position()) ? Qt::PointingHandCursor : Qt::OpenHandCursor);
        return;
    }
    if (!dragging && QLineF(pressed, e->position()).length() < 5)
        return;
    dragging = true;
    setCursor(Qt::ClosedHandCursor);
    centre -= (e->position() - last) / zoom;
    last = e->position();
    world = {};
    moved();
}

void WorldMap::mouseReleaseEvent(QMouseEvent *e) {
    if (e->button() != Qt::LeftButton || dragging) {
        dragging = false;
        return;
    }
    const Group *g = groupAt(e->position());
    if (!g)
        return;
    if (g->members.size() > listed && zoom < closest) {
        const QPointF at = toScreen(g->at);
        zoomBy(3, at);
        return;
    }
    QList<Receiver> there;
    for (int i : g->members)
        there << all[i];
    emit picked(there);
}

void WorldMap::wheelEvent(QWheelEvent *e) {
    zoomBy(std::pow(1.0018, e->angleDelta().y()), e->position());
    e->accept();
}

void WorldMap::keyPressEvent(QKeyEvent *e) {
    const QPointF middle(width() / 2.0, height() / 2.0);
    const double step = 80 / zoom;
    switch (e->key()) {
    case Qt::Key_Plus: return zoomBy(1.6, middle);
    case Qt::Key_Minus: return zoomBy(1 / 1.6, middle);
    case Qt::Key_Home: return showAll();
    case Qt::Key_Left: centre.rx() -= step; break;
    case Qt::Key_Right: centre.rx() += step; break;
    case Qt::Key_Up: centre.ry() -= step; break;
    case Qt::Key_Down: centre.ry() += step; break;
    default: return QWidget::keyPressEvent(e);
    }
    world = {};
    moved();
}

bool WorldMap::event(QEvent *e) {
    if (e->type() != QEvent::ToolTip)
        return QWidget::event(e);
    const auto h = static_cast<QHelpEvent *>(e);
    const Group *g = groupAt(h->pos());
    if (!g) {
        QToolTip::hideText();
    } else {
        QStringList l;
        for (int i : g->members.first(std::min<qsizetype>(g->members.size(), 5)))
            l << all[i].name.toHtmlEscaped(); // names come from strangers
        if (g->members.size() > l.size())
            l << tr("… und %1 weitere").arg(g->members.size() - l.size());
        QToolTip::showText(h->globalPos(), "<p style='white-space:pre'>" + l.join("<br>") + "</p>", this);
    }
    return true;
}
