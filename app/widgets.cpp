#include "widgets.h"

#include <QPainter>
#include <QWheelEvent>

#include "theme.h"

QLabel *label(const QString &text, const char *look, bool wrap) {
    auto l = new QLabel(text);
    l->setObjectName(look);
    l->setTextFormat(Qt::PlainText); // device names come from outside
    l->setWordWrap(wrap);
    return l;
}

QFrame *rule() {
    auto f = new QFrame;
    f->setObjectName("rule");
    return f;
}

Card::Card(const QString &title) {
    setObjectName("card");
    box = new QVBoxLayout(this);
    box->setContentsMargins(18, 14, 18, 16);
    box->setSpacing(8);
    if (!title.isEmpty()) {
        top = new QHBoxLayout;
        top->addWidget(label(title, "head"), 1);
        box->addLayout(top);
    }
}

Pill::Pill(const QString &t, Kind k, bool d) : words(t), kind(k), dot(d) { setSizePolicy(QSizePolicy::Fixed, QSizePolicy::Fixed); }

void Pill::set(const QString &t, Kind k) {
    if (t == words && k == kind)
        return;
    words = t;
    kind = k;
    setAccessibleName(t);
    updateGeometry();
    update();
}

QFont Pill::small() const {
    QFont f = font();
    f.setPixelSize(12);
    return f;
}

QSize Pill::sizeHint() const { return {QFontMetrics(small()).horizontalAdvance(words) + (dot ? 38 : 20), dot ? 28 : 22}; }

void Pill::paintEvent(QPaintEvent *) {
    const Theme &t = Theme::now();
    const QColor fg[] = {t.muted, t.ok, t.warn, t.bad}, bg[] = {t.line, t.okBg, t.warnBg, t.badBg};
    QPainter p(this);
    p.setRenderHint(QPainter::Antialiasing);
    p.setPen(Qt::NoPen);
    p.setBrush(bg[kind]);
    p.drawRoundedRect(rect(), height() / 2.0, height() / 2.0);
    if (dot) {
        p.setBrush(fg[kind]);
        p.drawEllipse(QPointF(16, height() / 2.0), 4, 4);
    }
    p.setFont(small());
    p.setPen(kind == Neutral ? t.text : fg[kind]);
    p.drawText(rect().adjusted(dot ? 26 : 0, 0, dot ? -10 : 0, 0), Qt::AlignCenter, words);
}

Toggle::Toggle(bool d) : dangerous(d) {
    setCheckable(true);
    setCursor(Qt::PointingHandCursor);
    setFocusPolicy(Qt::StrongFocus);
    setSizePolicy(QSizePolicy::Fixed, QSizePolicy::Fixed);
}

void Toggle::paintEvent(QPaintEvent *) {
    const Theme &t = Theme::now();
    QPainter p(this);
    p.setRenderHint(QPainter::Antialiasing);
    const QRectF r = QRectF(rect()).adjusted(2, 2, -2, -2);
    p.setPen(hasFocus() ? QPen(t.text, 2) : QPen(Qt::NoPen));
    p.setBrush(isChecked() ? (dangerous ? t.bad : t.accent) : t.line);
    p.drawRoundedRect(r, r.height() / 2, r.height() / 2);
    p.setPen(Qt::NoPen);
    p.setBrush(isChecked() ? t.on : t.muted);
    p.drawEllipse(QPointF(isChecked() ? r.right() - 11 : r.left() + 11, r.center().y()), 7, 7);
}

Bar::Bar() { setFixedHeight(6); }

void Bar::set(double l, bool a) {
    level = qBound(0.0, l, 1.0);
    alarm = a;
    update();
}

void Bar::paintEvent(QPaintEvent *) {
    const Theme &t = Theme::now();
    QPainter p(this);
    p.setRenderHint(QPainter::Antialiasing);
    p.setPen(Qt::NoPen);
    p.setBrush(t.line);
    p.drawRoundedRect(rect(), 3, 3);
    if (level > 0) {
        p.setBrush(alarm ? t.bad : t.accent);
        p.drawRoundedRect(QRectF(0, 0, qMax(6.0, level * width()), height()), 3, 3);
    }
}

void Combo::wheelEvent(QWheelEvent *e) { e->ignore(); }

void Combo::paintEvent(QPaintEvent *e) {
    QComboBox::paintEvent(e);
    QPainter p(this); // the style sheet removes the arrow
    p.setRenderHint(QPainter::Antialiasing);
    p.setPen(QPen(Theme::now().muted, 1.6, Qt::SolidLine, Qt::RoundCap, Qt::RoundJoin));
    const QPointF c(width() - 17, height() / 2.0);
    p.drawPolyline(QPolygonF{{c.x() - 4, c.y() - 2}, {c.x(), c.y() + 2}, {c.x() + 4, c.y() - 2}});
}

Flow::~Flow() { qDeleteAll(items); }

void Flow::setGeometry(const QRect &r) {
    QLayout::setGeometry(r);
    place(r, true);
}

QSize Flow::minimumSize() const {
    QSize s;
    for (auto i : items)
        if (!i->isEmpty())
            s = s.expandedTo(i->sizeHint());
    const auto m = contentsMargins();
    return s + QSize(m.left() + m.right(), m.top() + m.bottom());
}

int Flow::place(const QRect &outer, bool move) const {
    const auto m = contentsMargins();
    const QRect r = outer.marginsRemoved(m);
    int x = r.x(), y = r.y(), row = 0;
    for (auto i : items) {
        if (i->isEmpty()) // hidden
            continue;
        const QSize s = i->sizeHint();
        if (x > r.x() && x + s.width() > r.x() + r.width()) {
            x = r.x();
            y += row + spacing();
            row = 0;
        }
        if (move)
            i->setGeometry({{x, y}, s});
        x += s.width() + spacing();
        row = std::max(row, s.height());
    }
    return y + row - outer.y() + m.bottom();
}
