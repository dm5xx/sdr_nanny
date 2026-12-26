// Small building blocks that Qt does not have.
#pragma once
#include <QAbstractButton>
#include <QComboBox>
#include <QElapsedTimer>
#include <QFrame>
#include <QImage>
#include <QLabel>
#include <QLayout>
#include <QPixmap>
#include <QSlider>
#include <QVBoxLayout>

QLabel *label(const QString &text, const char *look, bool wrap = false); // look: an object name of the style sheet
QFrame *rule();

class Logo : public QWidget {
    Q_OBJECT
public:
    Logo();

protected:
    void paintEvent(QPaintEvent *) override;

private:
    QImage full;
    QPixmap fitted; // for the scaling of the screen it was last painted on
};

class Card : public QFrame {
    Q_OBJECT
public:
    explicit Card(const QString &title = {});
    QVBoxLayout *box;
    QHBoxLayout *top = nullptr;
};

// A coloured label with round ends.
class Pill : public QWidget {
    Q_OBJECT
public:
    enum Kind { Neutral, Good, Warning, Bad };
    explicit Pill(const QString &text = {}, Kind kind = Neutral, bool dot = false);
    void set(const QString &text, Kind kind);
    QString text() const { return words; }
    QSize sizeHint() const override;

protected:
    void paintEvent(QPaintEvent *) override;

private:
    QFont small() const;
    QString words;
    Kind kind;
    bool dot;
};

class Toggle : public QAbstractButton {
    Q_OBJECT
public:
    explicit Toggle(bool dangerous = false);
    QSize sizeHint() const override { return {46, 26}; }

protected:
    void paintEvent(QPaintEvent *) override;

private:
    bool dangerous;
};

class Bar : public QWidget {
    Q_OBJECT
public:
    Bar();
    void set(double level, bool alarm = false);

protected:
    void paintEvent(QPaintEvent *) override;

private:
    double level = 0;
    bool alarm = false;
};

// An "i" in a circle that explains the control beside it, on hovering and on a click.
class Hint : public QAbstractButton {
    Q_OBJECT
public:
    explicit Hint(const QString &text);
    QSize sizeHint() const override { return {18, 18}; }

protected:
    void paintEvent(QPaintEvent *) override;
};

// The wheel scrolls the page: it must not turn up a transmitter in passing.
class Slider : public QSlider {
    Q_OBJECT
public:
    Slider() : QSlider(Qt::Horizontal) {}

protected:
    void wheelEvent(QWheelEvent *e) override;
};

// A slider with its value beside it, and with a name and an explanation above it if it has a name.
class Level : public QWidget {
    Q_OBJECT
public:
    Level(const QString &name, const QString &help, const QString &unit, int lo, int hi, bool tenths = false); // tenths: all values are tenths of the unit
    void show(int value); // what the engine reports; the user's own value stays for a moment
    int value() const { return slider->value(); }

signals:
    void moved(int value); // by the user

private:
    void write(int value);
    QSlider *slider;
    QLabel *text;
    QString unit;
    bool tenths;
    QElapsedTimer hold;
};

// Rows of widgets that break like words.
class Flow : public QLayout {
public:
    using QLayout::QLayout;
    ~Flow() override;
    void addItem(QLayoutItem *i) override { items << i; }
    int count() const override { return int(items.size()); }
    QLayoutItem *itemAt(int i) const override { return items.value(i); }
    QLayoutItem *takeAt(int i) override { return i >= 0 && i < items.size() ? items.takeAt(i) : nullptr; }
    bool hasHeightForWidth() const override { return true; }
    int heightForWidth(int w) const override { return place({0, 0, w, 0}, false); }
    void setGeometry(const QRect &r) override;
    QSize sizeHint() const override { return minimumSize(); }
    QSize minimumSize() const override;

private:
    int place(const QRect &r, bool move) const; // the height
    QList<QLayoutItem *> items;
};

// The wheel scrolls the page, not the value.
class Combo : public QComboBox {
    Q_OBJECT
public:
    using QComboBox::QComboBox;

protected:
    void wheelEvent(QWheelEvent *e) override;
    void paintEvent(QPaintEvent *e) override;
};
