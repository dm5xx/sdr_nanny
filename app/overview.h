// The overview: receivers with their gain, transmitters, slices, connected programs.
#pragma once
#include <QElapsedTimer>
#include <QHash>
#include <QJsonArray>
#include <QJsonObject>
#include <QPushButton>
#include <QScrollArea>
#include <QSlider>
#include <QTimer>

#include "widgets.h"

QString frequency(double hz);             // 14.074,000 kHz
QString sUnits(double dbm, double hz);    // S9+10

// The table of what AetherSDR's controls do at a device (flex.MappingInfo), its parts in the given order.
void showMapping(QWidget *to, const QJsonArray &map, const QList<int> &order);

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
    QLabel *web; // for AetherSDR on a real FlexRadio
    Hint *webHint;
    QLabel *state, *peak, *over, *loss, *gainText;
    QWidget *controls;
    Bar *level;
    QSlider *slider;
    Toggle *automatic;
    QElapsedTimer hold; // the user's value stays until the engine reports it
    double blocks = -1, lost = 0;
};

class TRXCard : public Card {
    Q_OBJECT
public:
    explicit TRXCard(const QJsonObject &trx);
    void show(const QJsonObject &trx);
    void notKept(const QString &error); // the audio level could not be saved
    void flush(); // hands over a level that waits to be saved

signals:
    void driveMoved(int percent);
    void audioMoved(double db);
    void levelWanted(bool on);
    void unlockWanted();
    void levelled(double db); // found by measuring or set by hand: to be saved

private:
    void showMap(const QJsonArray &map);
    Pill *allowed;
    QLabel *state, *mic, *hints;
    Level *drive, *audio;
    QTimer *settled; // the hand has left the audio level
    int byHand = 0;  // tenths of a dB
    QLabel *lockText;
    QPushButton *unlockButton;
    QWidget *levelRow;
    QPushButton *levelButton;
    QLabel *levelText;
    int levels = -1; // found so far by this engine
    bool levelling = false;
    QString problem;
    QPushButton *more; // unfolds what AetherSDR's controls do here
    QWidget *mapped;
    QJsonArray shown;
};

// The real FlexRadio that is passed on.
class FlexCard : public Card {
    Q_OBJECT
public:
    FlexCard();
    void show(const QJsonObject &flex);

private:
    Pill *online;
    QLabel *state, *text;
};

// The port for listeners with a browser or an OpenWebRX program.
class BridgeCard : public Card {
    Q_OBJECT
public:
    BridgeCard();
    void show(const QJsonObject &bridge);

private:
    Pill *online;
    QLabel *state, *text;
};

class Overview : public QScrollArea {
    Q_OBJECT
public:
    Overview();
    void show(const QJsonObject &info, const QJsonArray &slices);
    void notKept(const QString &name, const QString &error);
    void flush();
    void clear(const QString &error, const QString &fix = {}); // the engine does not run; fix: what repair() opens

signals:
    void gain(const QString &name, double db);
    void autoGain(const QString &name);
    void drive(const QString &name, int percent);
    void audio(const QString &name, double db);
    void level(const QString &name, bool on);
    void unlock(const QString &name);
    void levelled(const QString &name, double db);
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
    FlexCard *flexCard;
    BridgeCard *bridgeCard;
    Card *sliceCard, *clientCard;
    QLabel *clientText;
    QHash<QString, TRXCard *> trxCards;
    struct Row {
        QWidget *all;
        QLabel *letter, *dial, *mode, *meter;
        Bar *bar;
        Pill *tx;
    };
    QList<Row> rows;
    QLabel *noSlices;
};
