// Small building blocks that Qt does not have.
#pragma once
#include <QAbstractButton>
#include <QComboBox>
#include <QFrame>
#include <QLabel>
#include <QLayout>
#include <QVBoxLayout>

QLabel *label(const QString &text, const char *look, bool wrap = false); // look: an object name of the style sheet
QFrame *rule();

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
