// Pictures of AetherSDR's controls, marked with what does not work at a device. Pictures and places: tools/aether_shots.py,
// what each control does: flex/aether.go.
#pragma once
#include <QJsonArray>
#include <QJsonObject>
#include <QPixmap>
#include <QPushButton>
#include <QScrollArea>

#include "widgets.h"

class AetherPicture : public QWidget {
    Q_OBJECT
public:
    enum Where { InAether, OnCard, Nowhere, Elsewhere }; // flex.InAether ...
    AetherPicture();
    void show(const QJsonArray &map); // flex.MappingInfo
    int where(const QString &control) const { return marks.value(control, {InAether, {}}).where; }
    bool hasHeightForWidth() const override { return true; }
    int heightForWidth(int w) const override;
    QSize sizeHint() const override { return image.size(); }

protected:
    void paintEvent(QPaintEvent *) override;
    bool event(QEvent *) override; // the explanation of the control under the mouse

private:
    struct Mark {
        int where;
        QString text;
    };
    double scale() const;
    QPixmap image;
    QHash<QString, QRect> places;
    QHash<QString, Mark> marks;
};

class AetherPage : public QScrollArea {
    Q_OBJECT
public:
    AetherPage();
    void load(const QJsonObject &description);          // keeps the chosen device
    void setInstalled(const QString &version);          // AetherSDR on this computer, or empty
    void setUnknown(const QStringList &what);           // what AetherSDR asked for and the engine does not know
    void choose(int device);
    void chooseReceiver(const QJsonArray &slices);      // the device behind the active slice; without slices nothing changes
    AetherPicture *picture;

private:
    int chosen() const;
    void tell();
    QJsonArray devices;
    QString checked, installed;
    QStringList unknown;
    Combo *device;
    QLabel *versions, *news;
    QWidget *table;
};
