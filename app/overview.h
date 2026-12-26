// The overview: receivers with their gain, transmitters, slices, connected programs.
#pragma once
#include <QElapsedTimer>
#include <QHash>
#include <QJsonArray>
#include <QJsonObject>
#include <QPushButton>
#include <QScrollArea>
#include <QSlider>

#include "widgets.h"

QString frequency(double hz);             // 14.074,000 kHz
QString sUnits(double dbm, double hz);    // S9+10

class SourceCard : public Card {
    Q_OBJECT
public:
    explicit SourceCard(const QJsonObject &source);
    void show(const QJsonObject &source);

signals:
    void gain(double db);
    void autoGain();

private:
    Pill *online;
    QLabel *state, *peak, *over, *loss, *gainText;
    QWidget *controls;
    Bar *level;
    QSlider *slider;
    Toggle *automatic;
    QElapsedTimer hold; // the user's value stays until the engine reports it
    double blocks = -1, lost = 0;
};

class Overview : public QScrollArea {
    Q_OBJECT
public:
    Overview();
    void show(const QJsonObject &info, const QJsonArray &slices);
    void clear(const QString &error, const QString &fix = {}); // the engine does not run; fix: what repair() opens

signals:
    void gain(const QString &name, double db);
    void autoGain(const QString &name);
    void repair();
    void restart();

private:
    void showTRX(const QJsonArray &trx);
    void showSlices(const QJsonArray &slices);
    void showClients(const QJsonArray &clients);

    QFrame *notice;
    QLabel *noticeText;
    QWidget *noticeButtons;
    QPushButton *noticeFix;
    QVBoxLayout *left, *right, *trxBox, *sliceBox;
    QHash<QString, SourceCard *> sources;
    Card *sliceCard, *clientCard;
    QLabel *clientText;
    QJsonArray trxShown;
    QList<QWidget *> trxCards;
    struct Row {
        QWidget *all;
        QLabel *letter, *dial, *mode, *meter;
        Bar *bar;
        Pill *tx;
    };
    QList<Row> rows;
    QLabel *noSlices;
};
